package engine

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// path の探索で 1 段を展開する所（下へ: その関数が呼んでいる関数）。
//
// 1 回の path で数百の関数を展開するので、1 段ごとの問い合わせを軽くする:
//   - 関数の定義は索引の控え（linkageOf）から引く。Definition は索引に無い名前
//     （strncmp、abort）でツリー全体を文字で探し、1 つで数秒かかる
//   - マクロと汎用品（likelyTrivial）は前線に入れない。マクロは本体で呼んでいる関数へ
//     つなぐ。前線の枠（pathCalleeFanout）をマクロで使い切ると、後ろの本物の呼び出しが
//     切れる（openssl の ssl3_get_record は 20 個のマクロの後ろで ->enc を呼ぶ）
//   - 関数ポインタの行き先は、メンバーごとに一度だけ引いて控える。行き先の定義も索引の
//     控えから引く（Targets は行き先ごとに Definition を引き、48 個で 8 秒かかる）

// pathState は 1 回の path（直接の呼び出しだけの探索と、関数ポインタも辿る探索）で
// 使い回す控え。
type pathState struct {
	lookups int                          // 関数ポインタの行き先を新しく引ける残りの回数
	stores  map[string][]memberStore     // メンバー → 名前で関数を入れている所
	posTab  map[string][]posTarget       // 型|メンバー → 位置で並べた表で入っている関数
	objects map[string][]string          // 表の名前|メンバー → その表に入っている関数（無ければ nil）
	ptrs    map[string][]string          // 関数ポインタの変数・配列・ローカルのコピー → 入っている関数
	macros  map[string]pathMacroInfo     // マクロ → 本体で呼んでいる関数など
	callers map[string][]search.CallSite // 型|メンバー|表 → そのメンバーを通して呼んでいる所
	raw     map[string][]search.CallSite // メンバー → そこへ書き込んでいる行（先に並列で引いたもの）
	// bounds は関数ポインタも辿る探索で、行き先を引けなかった呼び出し（経路が途切れた所）。
	// 直接の呼び出しだけの探索で途切れても、関数ポインタも辿る探索で越えたものは入れない
	bounds    []Boundary
	seenBound map[string]bool
	// avoid は通らない関数の名前（path --all が、見つけた経路の途中を外して別の経路を探す）
	avoid map[string]bool
	// stops は探索が先へ進めなかった呼び出し（種類|名前|渡した関数ごとに数える）。seenStop は数えた行
	stops    map[string]*PathStop
	seenStop map[string]bool
	// calleeHits は関数の定義（ファイル:行）→ その本体の呼び出し（path --all の探索どうしでも使い回す）
	calleeHits map[string][]search.CalleeHit
	// callerLooks は関数（名前@ファイル）→ 名前で呼んでいる所（同じく使い回す）
	callerLooks map[string]siteLookup
}

// addStop は先へ進めなかった呼び出しを 1 つ数える（同じ行の同じ名前は一度だけ）。
// passed は、関数を引数に受け取る呼び出しなら、渡している関数。
func (ps *pathState) addStop(kind, name, passed, fn, file string, line int, text string) {
	site := kind + "|" + name + "|" + passed + "|" + file + ":" + strconv.Itoa(line)
	if ps.seenStop[site] {
		return
	}
	ps.seenStop[site] = true
	key := kind + "|" + name + "|" + passed
	if st, ok := ps.stops[key]; ok {
		st.Count++
		return
	}
	ps.stops[key] = &PathStop{Kind: kind, Name: name, Passed: passed, Func: fn, File: file, Line: line, Text: text, Count: 1}
}

func newPathState() *pathState {
	return &pathState{
		lookups:     pathPointerLookups,
		stores:      map[string][]memberStore{},
		posTab:      map[string][]posTarget{},
		objects:     map[string][]string{},
		ptrs:        map[string][]string{},
		macros:      map[string]pathMacroInfo{},
		stops:       map[string]*PathStop{},
		seenStop:    map[string]bool{},
		callers:     map[string][]search.CallSite{},
		raw:         map[string][]search.CallSite{},
		seenBound:   map[string]bool{},
		calleeHits:  map[string][]search.CalleeHit{},
		callerLooks: map[string]siteLookup{},
	}
}

// pathCallerSites は fs の呼び出し元を、控えに無いものだけ並列に引く（callerSitesMany）。
func (e *Engine) pathCallerSites(ctx context.Context, ps *pathState, fs []ImpactFunc, dir string) []siteLookup {
	out := make([]siteLookup, len(fs))
	var miss []ImpactFunc
	var at []int
	for i, f := range fs {
		if l, ok := ps.callerLooks[f.Func+"@"+f.File]; ok {
			out[i] = l
			continue
		}
		miss = append(miss, f)
		at = append(at, i)
	}
	if len(miss) == 0 {
		return out
	}
	got := e.callerSitesMany(ctx, miss, dir)
	for k, i := range at {
		out[i] = got[k]
		if got[k].err == nil && ctx.Err() == nil {
			ps.callerLooks[miss[k].Func+"@"+miss[k].File] = got[k]
		}
	}
	return out
}

// pathCallees は abs の line 行から始まる関数の本体の呼び出し（控える）。
func (e *Engine) pathCallees(ctx context.Context, ps *pathState, abs string, line int) ([]search.CalleeHit, error) {
	k := abs + ":" + strconv.Itoa(line)
	if hits, ok := ps.calleeHits[k]; ok {
		return hits, nil
	}
	hits, _, _, err := search.FindCallees(ctx, abs, line, e.Root)
	if err == nil && ctx.Err() == nil {
		ps.calleeHits[k] = hits
	}
	return hits, err
}

// pathCacheKey は、path --all の何回もの探索で使い回す控え（関数ポインタの行き先を引いた
// 結果）を ctx に持たせる鍵。
type pathCacheKey struct{}

// withPathCache は、この ctx の中の探索どうしで、関数ポインタの行き先などの控えを共有させる。
// 探索ごとの答え（途切れた所、先へ進めなかった所、引ける残りの回数）は共有しない。
func withPathCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, pathCacheKey{}, newPathState())
}

// shareCaches は ctx に共有の控えがあれば、それを使う。
func (ps *pathState) shareCaches(ctx context.Context) {
	c, ok := ctx.Value(pathCacheKey{}).(*pathState)
	if !ok {
		return
	}
	ps.stores, ps.posTab, ps.objects, ps.macros, ps.callers, ps.raw = c.stores, c.posTab, c.objects, c.macros, c.callers, c.raw
	ps.calleeHits, ps.callerLooks = c.calleeHits, c.callerLooks
}

// addBound は途切れた所を 1 つ足す（同じ行は一度だけ）。
func (ps *pathState) addBound(b Boundary) {
	key := b.File + ":" + strconv.Itoa(b.Line) + ":" + b.Member
	if ps.seenBound[key] || len(ps.bounds) >= pathBoundaryMax {
		return
	}
	ps.seenBound[key] = true
	ps.bounds = append(ps.bounds, b)
}

// memberStore はメンバーに関数を名前で入れている所 1 つ（`.m = f`、`p->m = f`）。
type memberStore struct {
	fn    string
	owner string // 入れている先の型（辿れなければ空）
	site  search.CallSite
}

// pathDef は前線の関数（name、定義のファイル file）の定義の位置を返す。
func (e *Engine) pathDef(ctx context.Context, name, file, dir string) (Loc, bool) {
	l := e.linkageOf(ctx, name)
	var cands []funcDef
	for _, d := range l.defs {
		if file == "" || sameFile(d.File, file) {
			cands = append(cands, d)
		}
	}
	// ファイルが決まっていれば、そのファイルの最初の定義（#ifdef で書き分けた同じ関数）
	if len(cands) == 1 || (file != "" && len(cands) > 1) {
		return Loc{File: cands[0].File, Line: cands[0].Line}, e.underDir(cands[0].File, dir)
	}
	// 索引に無い（マクロが作った関数など）か、ファイルが決まらない。名前の定義を探す
	q := name
	if file != "" {
		q = name + "@" + file
	}
	r, err := e.Definition(ctx, q, "", dir)
	if err != nil || len(r.Hits) == 0 {
		return Loc{}, false
	}
	def := r.Hits[0]
	for _, h := range r.Hits {
		if h.Kind == "func" {
			def = h
			break
		}
	}
	return Loc{File: def.File, Line: def.Line}, true
}

// underDir は root からの相対パス rel が dir（空なら全体）の下にあるか。
func (e *Engine) underDir(rel, dir string) bool {
	if dir == "" || rel == "" {
		return true
	}
	scope, err := e.Dir(dir)
	if err != nil {
		return false
	}
	abs := e.Abs(rel)
	return search.PathUnder(abs, scope)
}

// pathExpandDown は name が呼んでいる関数を1段ぶん返す。file を渡すと、そのファイルの
// 定義から見る。呼び出し先ごとに、どのファイルの定義に届くかを付ける。
//
// 関数の引数やローカル変数を呼んでいる所は、同名の関数への呼び出しとしては扱わない
// （C では変数が隠す）。withPtr のときは、その変数とメンバー（`o->read(...)`）に
// 入れている関数も行き先にし、行き先を引けなかった呼び出しを ps.bounds に集める。
// lineAt は file の line 行のコードの部分（コメントと文字列を除く）。無ければ空。
func lineAt(abs string, line int) string {
	lines, err := search.CachedLines(abs)
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	return search.CodeLines(lines[line-1 : line])[0]
}

// meets は、上から見つけた関数かどうか（出会う所）。呼び出し先が多くて枠（pathCalleeFanout）を
// 超えても、出会う所への段は捨てない（捨てると、短い経路を見落として長い経路を返す）。
//
// ツリーに定義の無い名前を呼んでいる所は、先へ進めなかった所として ps に数える。ツリーの外の
// 関数にツリーの中の関数を渡している所（`get_tree_bdev(fc, ext4_fill_super)`）は、withPtr の
// ときは渡した関数への段（確かさは low）にする。外の関数がそれを呼び返すかは読めない。
func (e *Engine) pathExpandDown(ctx context.Context, ps *pathState, pm *pathMeet, name, file, dir, goal string, truncated *bool, withPtr bool, meets func(name, file string) bool) []pathEdge {
	def, ok := e.pathDef(ctx, name, file, dir)
	if !ok {
		return nil
	}
	abs := e.Abs(def.File)
	hits, err := e.pathCallees(ctx, ps, abs, def.Line)
	if err != nil {
		return nil
	}
	sc := scopeAt(abs, def.Line)
	// 行き先そのものへの段は枠で切らない。直接の呼び出しと関数ポインタの行き先は、
	// 別々の枠で数える（直接の呼び出しが多くても、ポインタを通す呼び出しを捨てない）
	var toGoal, direct, viaPtr, over []pathEdge
	addDirect := func(ed pathEdge) {
		if ed.peer == goal {
			toGoal = append(toGoal, ed)
			return
		}
		if len(direct) == pathCalleeFanout {
			if meets != nil && meets(ed.peer, ed.peerFile) {
				toGoal = append(toGoal, ed)
				return
			}
			*truncated = true
			ed.overflow = true
			over = append(over, ed)
			return
		}
		direct = append(direct, ed)
	}
	for _, h := range hits {
		text := strings.TrimSpace(h.Text)
		switch {
		case h.Indirect:
			if !withPtr {
				continue
			}
			eds, resolved := e.pathPointerEdges(ctx, ps, pm, name+"@"+file, h, def.File, sc, goal, truncated)
			if !resolved {
				ps.addBound(Boundary{Func: name, File: def.File, Line: h.CallLine, Member: h.Name, Text: text})
			}
			for _, ed := range eds {
				if ed.peer == goal {
					toGoal = append(toGoal, ed)
				} else {
					viaPtr = append(viaPtr, ed)
				}
			}
		case sc.isLocal(h.Name):
			if !withPtr {
				continue
			}
			targets, _ := e.pointerTargets(ctx, sc, h.Name)
			for _, t := range e.pathPointers(ps, "local|"+abs+":"+strconv.Itoa(sc.start)+"|"+h.Name, truncated, func() []string {
				return e.copiedTargets(ctx, abs, sc, h.Name)
			}) {
				if !slices.Contains(targets, t) {
					targets = append(targets, t)
				}
			}
			if len(targets) == 0 {
				ps.addBound(Boundary{Func: name, File: def.File, Line: h.CallLine, Member: h.Name, Text: text, Local: true})
			}
			for _, tg := range targets {
				peerFile := e.reaches(ctx, e.linkageOf(ctx, tg), def.File)
				ed := pathEdge{peer: tg, file: def.File, callLine: h.CallLine, text: text, peerFile: peerFile, via: h.Name}
				if tg == goal {
					toGoal = append(toGoal, ed)
				} else {
					viaPtr = append(viaPtr, ed)
				}
			}
		case h.Name == name:
			// 自分自身（再帰）は経路を伸ばさない。ただし行き先が自分（path F F）なら、それが
			// 答えの 1 段。`int f(void) {` の見出しの f( は呼び出しではない
			if h.Name == goal && !search.SignatureOnLine(lineAt(abs, h.CallLine), name) {
				toGoal = append(toGoal, pathEdge{peer: h.Name, file: def.File, callLine: h.CallLine, text: text, peerFile: def.File})
			}
		default:
			l := e.linkageOf(ctx, h.Name)
			if len(l.defs) > 0 {
				if h.Name == goal || !likelyTrivial(h.Name, "") {
					addDirect(pathEdge{peer: h.Name, file: def.File, callLine: h.CallLine, text: text, peerFile: e.reaches(ctx, l, def.File)})
				}
				continue
			}
			if h.Name == goal {
				// 行き先がマクロやツリーの外の関数でも、そこへの段は経路になる
				toGoal = append(toGoal, pathEdge{peer: h.Name, file: def.File, callLine: h.CallLine, text: text})
				continue
			}
			// 関数の外の関数ポインタの変数か、その配列
			if e.isPtrVar(ctx, h.Name) {
				if !withPtr {
					continue
				}
				own := e.staticVarFile(ctx, h.Name, abs)
				fns := e.pathPointers(ps, "var|"+own+"|"+h.Name, truncated, func() []string {
					ts, _, err := e.ptrVarTargets(ctx, h.Name, e.Root, abs, false)
					if err != nil {
						return nil
					}
					var out []string
					for _, t := range ts {
						if len(e.linkageOf(ctx, t.Func).defs) > 0 {
							out = append(out, t.Func)
						}
					}
					return out
				})
				if len(fns) == 0 {
					ps.addBound(Boundary{Func: name, File: def.File, Line: h.CallLine, Member: h.Name, Text: text})
				}
				for _, fn := range fns {
					ed := pathEdge{peer: fn, file: def.File, callLine: h.CallLine, text: text, via: h.Name,
						peerFile: e.reaches(ctx, e.linkageOf(ctx, fn), def.File)}
					if fn == goal {
						toGoal = append(toGoal, ed)
					} else {
						viaPtr = append(viaPtr, ed)
					}
				}
				continue
			}
			// 関数の定義が無い名前は前線に入れない。マクロなら本体で呼んでいる関数へつなぐ
			mi := e.pathMacro(ctx, ps, h.Name)
			for _, fn := range mi.fns {
				if fn == name {
					continue
				}
				addDirect(pathEdge{peer: fn, file: def.File, callLine: h.CallLine, text: text, peerFile: e.reaches(ctx, e.linkageOf(ctx, fn), def.File)})
			}
			if mi.pasted {
				ps.addStop(StopPasted, h.Name, "", name, def.File, h.CallLine, text)
			}
			if mi.defined || likelyTrivial(h.Name, "") {
				continue
			}
			// ツリーに定義の無い名前（ツリーの外の関数か、外のマクロ）
			cbs := e.passedFuncs(ctx, abs, h.CallLine, h.Name, sc)
			if len(cbs) == 0 {
				kind := StopOutside
				if macroLikeName(h.Name) {
					kind = StopOutsideMacro
				}
				ps.addStop(kind, h.Name, "", name, def.File, h.CallLine, text)
				continue
			}
			for _, cb := range cbs {
				ps.addStop(StopCallback, h.Name, cb, name, def.File, h.CallLine, text)
				if !withPtr {
					continue
				}
				ed := pathEdge{peer: cb, file: def.File, callLine: h.CallLine, text: text, via: viaCallback + h.Name,
					peerFile: e.reaches(ctx, e.linkageOf(ctx, cb), def.File)}
				if cb == goal {
					toGoal = append(toGoal, ed)
				} else {
					viaPtr = append(viaPtr, ed)
				}
			}
		}
	}
	return append(append(append(toGoal, direct...), viaPtr...), over...)
}

// pathPointers は key の行き先を控えから返す。無ければ find で引く（回数の枠を 1 つ使う）。
func (e *Engine) pathPointers(ps *pathState, key string, truncated *bool, find func() []string) []string {
	if fns, ok := ps.ptrs[key]; ok {
		return fns
	}
	if ps.lookups <= 0 {
		*truncated = true
		return nil
	}
	ps.lookups--
	fns := find()
	ps.ptrs[key] = fns
	return fns
}

// viaCallback は、ツリーの外の関数に渡した関数への段の印（pathEdge.via、Step.Via の頭）。
const viaCallback = "callback "

// passedFuncs は file の line 行の name(...) の呼び出しに、引数としてそのまま渡している
// ツリーの中の関数（`f`、`&f`、`(cast)f`）を返す。引数やローカル変数は除く。
func (e *Engine) passedFuncs(ctx context.Context, abs string, line int, name string, sc funcScope) []string {
	args, ok := callArgs(abs, line, name)
	if !ok {
		return nil
	}
	var out []string
	for _, a := range args {
		m := rePassedFunc.FindStringSubmatch(strings.TrimSpace(a))
		if m == nil || sc.isLocal(m[1]) || cKeyword[m[1]] {
			continue
		}
		if len(e.linkageOf(ctx, m[1]).defs) == 0 {
			continue
		}
		out = append(out, m[1])
	}
	return out
}

var rePassedFunc = regexp.MustCompile(`^(?:\([^()]*\)\s*)*&?\s*\(?\s*([A-Za-z_]\w*)\s*\)?$`)

// macroLikeName は名前が大文字だけ（数字と _ は問わない）で書かれているか。ツリーに
// 定義の無い名前のうち、これはマクロだろうとして分ける。
func macroLikeName(name string) bool {
	letter := false
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
			return false
		case r >= 'A' && r <= 'Z':
			letter = true
		}
	}
	return letter
}

// pathMacroInfo は path が見るマクロの控え。
type pathMacroInfo struct {
	fns     []string // 本体で呼んでいる関数（索引に定義のあるもの）
	defined bool     // ツリーに #define がある
	pasted  bool     // 本体で ## を使って名前を組み立てている
}

// rePastedCall は、## でつないだ名前を呼んでいる所（`name##_init(x)`、`do_##op(x)`）。
// 変数の名前を作るだけの ## （`var##__state`）は呼び出しではないので見ない。
var rePastedCall = regexp.MustCompile(`\w\s*##\s*\w+\s*\(|##\s*\w+\s*\(`)

// pathMacro はマクロ name を引いて控える。ツリーに #define の無い名前は defined が false。
func (e *Engine) pathMacro(ctx context.Context, ps *pathState, name string) pathMacroInfo {
	if mi, ok := ps.macros[name]; ok {
		return mi
	}
	var mi pathMacroInfo
	for _, h := range e.indexDefs(ctx, name) {
		if h.Kind != "define" {
			continue
		}
		mi.defined = true
		if likelyTrivial(name, "") {
			break
		}
		abs := e.Abs(h.File)
		line, ok := indexLine(abs, name, h)
		if !ok {
			continue
		}
		if d, ok := macroAt(abs, line); ok && d.Name == name {
			mi.pasted = rePastedCall.MatchString(d.Body)
		}
		mi.fns = e.macroCallees(ctx, name, Loc{File: e.Rel(abs), Line: line})
		break
	}
	ps.macros[name] = mi
	return mi
}

// pathPointerEdges は、関数ポインタのメンバーを通す呼び出し h の行き先を返す。2 つ目の
// 戻り値は行き先が引けたか（引けなければ、経路が途切れた所として言う）。
//
//   - 受け手が名前の付いた表そのもの（`idle_sched_class.pick_task(...)`）なら、その表に
//     入っている関数だけ
//   - 受け手の式（`s->method->ssl3_enc`）の型が辿れれば、その型のメンバーに入れている関数
//     だけ。行き先が入れられているメンバーで型が合えば、行き先を引かずに行き先へつなぐ
func (e *Engine) pathPointerEdges(ctx context.Context, ps *pathState, pm *pathMeet, from string, h search.CalleeHit, defFile string, sc funcScope, goal string, truncated *bool) ([]pathEdge, bool) {
	text := strings.TrimSpace(h.Text)
	via := "." + h.Name
	edge := func(fn string) pathEdge {
		return pathEdge{peer: fn, file: defFile, callLine: h.CallLine, text: text, via: via,
			peerFile: e.reaches(ctx, e.linkageOf(ctx, fn), defFile)}
	}
	chain := splitChain(h.Receiver)
	if len(chain) == 1 && !sc.isLocal(chain[0]) {
		if fns := e.pathObjectEntries(ctx, ps, chain[0], h.Name); fns != nil {
			var out []pathEdge
			for _, fn := range fns {
				if fn == goal || len(e.linkageOf(ctx, fn).defs) > 0 {
					out = append(out, edge(fn))
				}
			}
			return out, len(out) > 0
		}
	}
	owner := ""
	if chain != nil {
		if o, ok, _ := e.chainStruct(e.Abs(defFile), h.CallLine, chain); ok {
			owner = o
		}
	}
	if owner == "" {
		owner = e.uniqueOwner(h.Name)
	}
	if owner != "" {
		if o, _, ok := search.StructMembers(e.Root, owner); ok {
			owner = o
		}
	}
	// 上から見つけた関数がこのメンバーに入っていれば、そこへつなぐ（行き先を引かない）
	var met []pathEdge
	for _, st := range pm.addCall(h.Name, owner, downCall{key: from, file: defFile, callLine: h.CallLine, text: text}) {
		n, f := splitQualified(st.key)
		ed := edge(n)
		if f != "" {
			ed.peerFile = f
		}
		ed.untyped = st.untyped
		met = append(met, ed)
	}
	if len(met) > 0 {
		return met, true
	}
	_, cached := ps.stores[h.Name]
	if !cached {
		if ps.lookups <= 0 {
			*truncated = true
			return nil, false
		}
		ps.lookups--
	}
	fns, typed := e.pathMemberTargets(ctx, ps, owner, h.Name, h.Subscript)
	// 行き先が数十あると（postgres の ExecProcNode）上限で切れる。経路の行き先が
	// その中にあれば先に置く
	sort.SliceStable(fns, func(i, j int) bool { return fns[i] == goal && fns[j] != goal })
	var out []pathEdge
	for _, fn := range fns {
		if len(e.linkageOf(ctx, fn).defs) == 0 && fn != goal {
			continue
		}
		if len(out) == pathPointerFanout {
			*truncated = true
			break
		}
		ed := edge(fn)
		ed.untyped = !typed
		out = append(out, ed)
	}
	return out, len(out) > 0
}

// pathStores はメンバー member に関数を名前で入れている所を返す（控える）。
func (e *Engine) pathStores(ctx context.Context, ps *pathState, member string) []memberStore {
	if st, ok := ps.stores[member]; ok {
		return st
	}
	sites, err := ps.raw[member], error(nil)
	if _, ok := ps.raw[member]; !ok {
		sites, err = e.assignSites(ctx, member)
	}
	var out []memberStore
	if err == nil {
		reAssigned := regexp.MustCompile(`(?:\.|->)\s*` + regexp.QuoteMeta(member) +
			`\s*=\s*(?:\([^()]*\)\s*)?&?\s*([A-Za-z_]\w*)\s*(?:[,;}]|$)`)
		reOwnerExpr := regexp.MustCompile(`([A-Za-z_]\w*` + subsPat + `(?:\s*(?:->|\.)\s*[A-Za-z_]\w*` + subsPat + `)*)\s*(?:->|\.)\s*` + regexp.QuoteMeta(member) + `\s*=`)
		declOwner := map[string]string{}
		for _, s := range sites {
			m := reAssigned.FindStringSubmatch(s.Text)
			if m == nil || m[1] == "NULL" || m[1] == "nullptr" || m[1] == "0" {
				continue
			}
			// 引数をそのまま入れている所（`node->m = function`）は、関数の名前ではない
			if !s.Table && s.Func != "" && isParamOf(s, m[1]) {
				continue
			}
			out = append(out, memberStore{fn: m[1], owner: e.siteOwner(s, member, reOwnerExpr, declOwner), site: s})
		}
	}
	ps.stores[member] = out
	return out
}

// assignSites はメンバー member へ書き込んでいる行を集める（ツリー全体の検索 1 回）。
func (e *Engine) assignSites(ctx context.Context, member string) ([]search.CallSite, error) {
	sites, _, _, err := search.FindRefSites(ctx, search.RefQuery{
		Word: member, Root: e.Root, Scope: e.Root, AssignOnly: true, Limit: targetsSiteLimit,
	})
	return sites, err
}

// prefetchStores は、これから下へ展開する関数 batch が関数ポインタのメンバーを通して呼んで
// いるもののうち、まだ引いていないメンバーへの書き込みを、まとめて並列に引いておく。
// 1 つ引くのに数百 ms かかり、展開の順に 1 つずつ引くと、それだけで十数秒になる。
func (e *Engine) prefetchStores(ctx context.Context, ps *pathState, batch []string, dir string) {
	var members []string
	queued := map[string]bool{}
	for _, key := range batch {
		if len(members) >= ps.lookups {
			break
		}
		name, file := splitQualified(key)
		def, ok := e.pathDef(ctx, name, file, dir)
		if !ok {
			continue
		}
		hits, err := e.pathCallees(ctx, ps, e.Abs(def.File), def.Line)
		if err != nil {
			continue
		}
		for _, h := range hits {
			_, done := ps.stores[h.Name]
			_, got := ps.raw[h.Name]
			if !h.Indirect || done || got || queued[h.Name] || len(members) >= ps.lookups {
				continue
			}
			queued[h.Name] = true
			members = append(members, h.Name)
		}
	}
	if len(members) < 2 {
		return // 1 つなら、使うときに引けばよい
	}
	out := make([][]search.CallSite, len(members))
	errs := make([]error, len(members))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, m := range members {
		wg.Add(1)
		go func(i int, m string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i], errs[i] = e.assignSites(ctx, m)
		}(i, m)
	}
	wg.Wait()
	for i, m := range members {
		if errs[i] == nil {
			ps.raw[m] = out[i]
		}
	}
}

// pathMemberTargets は型 owner（空なら分からない）のメンバー member に入っている関数を返す。
// 型が分かれば、その型として入れている所と、その型の位置で並べた表。型が合う所が無ければ
// 型を辿れなかった所も入れる。typed は、呼ぶ側と入れる側の両方で型が分かって合わせたこと。
func (e *Engine) pathMemberTargets(ctx context.Context, ps *pathState, owner, member string, array bool) (fns []string, typed bool) {
	var matched, unknown []string
	seen := map[string]bool{}
	add := func(list *[]string, fn string) {
		if !seen[fn] {
			seen[fn] = true
			*list = append(*list, fn)
		}
	}
	for _, st := range e.pathStores(ctx, ps, member) {
		switch {
		case st.owner == "":
			add(&unknown, st.fn)
		case owner == "" || st.owner == owner:
			add(&matched, st.fn)
		}
	}
	if owner != "" {
		key := owner + "|" + member
		pos, ok := ps.posTab[key]
		if !ok {
			pos, _ = e.positionalTargets(ctx, owner, member, e.Root)
			ps.posTab[key] = pos
		}
		for _, pt := range pos {
			add(&matched, pt.fn)
		}
	}
	// 配列のメンバーの要素（`p->tbl[i](x)`）
	if array {
		key := owner + "|" + member + "[]"
		fns, ok := ps.ptrs[key]
		if !ok {
			stores, _, err := e.arrayStores(ctx, member, e.Root, true)
			if err == nil {
				declOwner := map[string]string{}
				for _, st := range stores {
					if !st.site.Table && st.site.Func != "" && isParamOf(st.site, st.fn) {
						continue
					}
					o := e.arrayOwner(st.site, member, declOwner)
					if owner != "" && o == owner {
						fns = append(fns, st.fn)
					} else if owner == "" || o == "" {
						add(&unknown, st.fn)
					}
				}
			}
			ps.ptrs[key] = fns
		}
		for _, fn := range fns {
			add(&matched, fn)
		}
	}
	if len(matched) == 0 {
		return unknown, false
	}
	return matched, owner != ""
}

// pathObjectEntries は名前の付いた表 object の、メンバー member に入っている関数を返す。
// その表の初期化子が見つからなければ nil（ポインタの変数かもしれない）。
func (e *Engine) pathObjectEntries(ctx context.Context, ps *pathState, object, member string) []string {
	key := object + "|" + member
	if fns, ok := ps.objects[key]; ok {
		return fns
	}
	var fns []string
	for _, st := range e.pathStores(ctx, ps, member) {
		lines, err := search.CachedLines(st.site.File)
		if err != nil {
			continue
		}
		// 表の宣言の行。名前をマクロで組み立てる表は、索引が表として見ないので自分で遡る
		start := st.site.Line
		if !st.site.Table {
			start = initializerStart(lines, st.site.CallLine, st.fn)
		}
		if start < 1 || start > len(lines) {
			continue
		}
		decl := lines[start-1]
		if !strings.Contains(decl, "=") && start > 1 {
			decl = lines[start-2] + " " + decl
		}
		decl, _, _ = strings.Cut(decl, "=")
		if e.declNames(ctx, decl, object) {
			fns = append(fns, st.fn)
		}
	}
	ps.objects[key] = fns
	return fns
}

// initializerStart は line 行の fn を囲む初期化子（`... = {`）の `{` がある行を返す。
// 関数の本体の中（`=` の無い `{`）や、遡り過ぎたときは 0。
func initializerStart(lines []string, line int, fn string) int {
	if line < 1 || line > len(lines) {
		return 0
	}
	depth := 0
	for i := line; i >= 1 && i > line-400; i-- {
		l := lines[i-1]
		if i == line {
			// 同じ行の、入れている名前より前だけを見る（`x = { .read = f };`）
			if k := strings.LastIndex(l, fn); k >= 0 {
				l = l[:k]
			}
		}
		for j := len(l) - 1; j >= 0; j-- {
			switch l[j] {
			case '}':
				depth++
			case '{':
				if depth == 0 {
					head := l[:j]
					if strings.TrimSpace(head) == "" && i > 1 {
						head = lines[i-2]
					}
					if strings.HasSuffix(strings.TrimSpace(head), "=") {
						return i
					}
					return 0
				}
				depth--
			}
		}
	}
	return 0
}

var reDeclMacro = regexp.MustCompile(`^\s*(?:(?:static|const|extern)\s+)*([A-Za-z_]\w*)\s*\(([^()]*)\)`)

// declNames は表の宣言（`=` より前）が object という名前の変数を宣言しているかを返す。
// 名前をマクロで組み立てる宣言（`DEFINE_SCHED_CLASS(idle)` が `idle_sched_class` を作る）は、
// マクロの本体に引数を入れ、## をつないで読む。
func (e *Engine) declNames(ctx context.Context, decl, object string) bool {
	reObj := regexp.MustCompile(`\b` + regexp.QuoteMeta(object) + `\b`)
	if reObj.MatchString(decl) {
		return true
	}
	m := reDeclMacro.FindStringSubmatch(decl)
	if m == nil {
		return false
	}
	var args []string
	for _, a := range strings.Split(m[2], ",") {
		args = append(args, strings.TrimSpace(a))
	}
	for _, h := range e.indexDefs(ctx, m[1]) {
		if h.Kind != "define" {
			continue
		}
		abs := e.Abs(h.File)
		line, ok := indexLine(abs, m[1], h)
		if !ok {
			continue
		}
		d, ok := macroAt(abs, line)
		if !ok || d.Name != m[1] || len(d.Params) != len(args) {
			continue
		}
		body := d.Body
		for i, p := range d.Params {
			body = regexp.MustCompile(`#?\b`+regexp.QuoteMeta(p)+`\b`).ReplaceAllLiteralString(body, args[i])
		}
		body = regexp.MustCompile(`\s*##\s*`).ReplaceAllString(body, "")
		if reObj.MatchString(body) {
			return true
		}
	}
	return false
}

// pathMeet は、関数ポインタのメンバーを通して両側の前線を出会わせるための控え。
// 上（呼び出し元の側）から見つけた関数が入れられているメンバーと、下から見つけた
// メンバーを通す呼び出しを、メンバーの名前ごとに持つ。型が分かる側どうしは型も合わせる。
type pathMeet struct {
	stores map[string][]storedFunc // メンバー → そこに入れられている、上から見つけた関数
	calls  map[string][]downCall   // メンバー → そこを通す、下から見つけた呼び出し
}

type storedFunc struct {
	key   string // `名前@ファイル`
	owner string // メンバーの持ち主の型（辿れなければ空）
}

type downCall struct {
	key      string // 呼んでいる関数（`名前@ファイル`）
	owner    string
	file     string
	callLine int
	text     string
}

func newPathMeet() *pathMeet {
	return &pathMeet{stores: map[string][]storedFunc{}, calls: map[string][]downCall{}}
}

// ownersMatch は、メンバーの持ち主の型が合うか。片方でも分からなければ合うとみなす
// （名前だけでつなぐ）。その段は型を確かめていないので、untyped で印を付ける。
func ownersMatch(a, b string) bool { return a == "" || b == "" || a == b }

// untyped は、型を確かめずに名前だけでつないだか。
func untyped(a, b string) bool { return a == "" || b == "" }

// metFunc は下から見つけた呼び出しに出会った、上から見つけた関数。
type metFunc struct {
	key     string
	untyped bool // メンバーの持ち主の型を、どちらかの側で辿れていない
}

// addStore は上から見つけた関数 key がメンバー member（型 owner）に入っていることを控え、
// そのメンバーを通す呼び出しを下から見つけていれば、その 1 つを返す。型の分かる呼び出しを先に選ぶ。
func (pm *pathMeet) addStore(member, owner, key string) (dc downCall, typeUnknown, ok bool) {
	dup := false
	for _, st := range pm.stores[member] {
		if st.key == key && st.owner == owner {
			dup = true
		}
	}
	if !dup {
		pm.stores[member] = append(pm.stores[member], storedFunc{key: key, owner: owner})
	}
	for _, c := range pm.calls[member] {
		if ownersMatch(c.owner, owner) {
			if !untyped(c.owner, owner) {
				return c, false, true
			}
			if !ok {
				dc, typeUnknown, ok = c, true, true
			}
		}
	}
	return dc, typeUnknown, ok
}

// addCall は下から見つけた、メンバーを通す呼び出しを控え、そのメンバーに入っている
// 上から見つけた関数を返す。
func (pm *pathMeet) addCall(member, owner string, c downCall) []metFunc {
	c.owner = owner
	pm.calls[member] = append(pm.calls[member], c)
	var out []metFunc
	for _, st := range pm.stores[member] {
		if ownersMatch(owner, st.owner) {
			out = append(out, metFunc{key: st.key, untyped: untyped(owner, st.owner)})
		}
	}
	return out
}

// goalMembers は goal（キーは key）が入れられている関数ポインタのメンバーを pm に控える。
// 最初に下へ展開する前に、行き先そのものが入っているメンバーを知っておく。
func (e *Engine) goalMembers(ctx context.Context, pm *pathMeet, goal, key, dir string) {
	sites, _, _, err := e.callerSites(ctx, goal, dir, "")
	if err != nil {
		return
	}
	for _, s := range sites {
		if !s.Table && !s.Indirect {
			continue
		}
		for _, sl := range e.siteStores(ctx, s, goal) {
			pm.addStore(sl.Member, sl.Struct, key)
		}
	}
}

// siteStores は、関数 fn を値として使っている所 s が fn を入れている関数ポインタのメンバーと、
// その持ち主の型（辿れなければ空）を返す。`p->m = fn`、`.m = fn`、位置で並べた表のほか、
// fn を引数で受け取ってメンバーに入れる関数（`set_handler(node, fn)` の中の `node->m = h`）も見る。
func (e *Engine) siteStores(ctx context.Context, s search.CallSite, fn string) []Slot {
	if s.Table {
		if slot, ok := e.tableSlot(s.File, s.Line, s.CallLine, fn); ok {
			return []Slot{slot}
		}
	}
	reStore := regexp.MustCompile(`(?:->|\.)\s*([A-Za-z_]\w*)\s*=\s*(?:\([^()]*\)\s*)?&?\s*` + regexp.QuoteMeta(fn) + `\b`)
	if m := reStore.FindStringSubmatch(s.Text); m != nil {
		reOwner := regexp.MustCompile(`([A-Za-z_]\w*` + subsPat + `(?:\s*(?:->|\.)\s*[A-Za-z_]\w*` + subsPat + `)*)\s*(?:->|\.)\s*` + regexp.QuoteMeta(m[1]) + `\s*=`)
		owner := e.siteOwner(s, m[1], reOwner, map[string]string{})
		if owner == "" {
			// 表の型をマクロで書いた（DEFINE_SCHED_CLASS）。メンバーの名前を持つ struct が 1 つならそれ
			owner = e.uniqueOwner(m[1])
		}
		return []Slot{{Member: m[1], Struct: owner}}
	}
	if s.Table {
		return nil
	}
	callee, n, ok := passedAt(callTextAround(s.File, s.CallLine), fn)
	if !ok {
		return nil
	}
	var out []Slot
	for member, owner := range e.paramStores(ctx, callee, n) {
		out = append(out, Slot{Member: member, Struct: owner})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Member < out[j].Member })
	return out
}

// paramStores は関数 fn の n 番目の引数を、そのまま関数ポインタのメンバーに入れている所の
// メンバーと型（postgres の ExecSetExecProcNode の `node->ExecProcNodeReal = function`）。
func (e *Engine) paramStores(ctx context.Context, fn string, n int) map[string]string {
	l := e.linkageOf(ctx, fn)
	if len(l.defs) != 1 {
		return nil
	}
	abs := e.Abs(l.defs[0].File)
	lines, err := search.CachedLines(abs)
	if err != nil {
		return nil
	}
	start := l.defs[0].Line
	p := paramName(lines, start, n)
	if p == "" {
		return nil
	}
	end := start
	for _, fr := range search.FunctionRanges(lines) {
		if fr.Start <= start && start <= fr.End {
			end = fr.End
			break
		}
	}
	re := regexp.MustCompile(`([A-Za-z_][\w]*(?:\s*(?:->|\.)\s*[A-Za-z_]\w*)*)\s*(?:->|\.)\s*([A-Za-z_]\w*)\s*=\s*(?:\([^()]*\)\s*)?` + regexp.QuoteMeta(p) + `\s*;`)
	out := map[string]string{}
	for i := start; i <= end && i <= len(lines); i++ {
		m := re.FindStringSubmatch(lines[i-1])
		if m == nil {
			continue
		}
		owner := ""
		if chain := splitChain(m[1]); chain != nil {
			if o, ok, _ := e.chainStruct(abs, i, chain); ok {
				owner = o
			}
		}
		out[m[2]] = owner
	}
	return out
}

// onlyAsMember は行 text の中の name が、どれもメンバー（`->name`、`.name`）として
// 書かれているかを返す。`s->method->ssl3_enc->mac(...)` の ssl3_enc は、同じ名前の
// 関数を値として使っているのではない。
func onlyAsMember(text, name string) bool {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return false
	}
	for _, loc := range locs {
		before := strings.TrimRight(text[:loc[0]], " \t")
		if !strings.HasSuffix(before, "->") && !(strings.HasSuffix(before, ".") && !strings.HasSuffix(before, "..")) {
			return false
		}
	}
	return true
}

// pathMemberCallers は型 slot.Struct のメンバー slot.Member を通して呼んでいる所を返す
// （表 table に入っている関数に届くもの。控える）。型が分からなければ引かない。
func (e *Engine) pathMemberCallers(ctx context.Context, ps *pathState, slot Slot, table string) []search.CallSite {
	if slot.Struct == "" || slot.Member == "" {
		return nil
	}
	key := slot.Struct + "|" + slot.Member + "|" + table
	if sites, ok := ps.callers[key]; ok {
		return sites
	}
	if ps.lookups <= 0 {
		return nil
	}
	ps.lookups--
	sites, _ := e.memberCallSites(ctx, slot, table)
	ps.callers[key] = sites
	return sites
}
