package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// macroWaitBudget は定義が見つからなかったときに、マクロ名の表の読み込みを待つ長さ。
// サイドカーが無い初回のカーネル規模の tags では間に合わず、ヒントが出ないだけで済ませる。
const macroWaitBudget = 3 * time.Second

// rg の全域スキャンの天井。巨大なツリーやネットワークドライブで待たされ続けないため。
const defSearchTimeout = 8 * time.Second

// Def は定義の1件。
type Def struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Kind   string `json:"kind"`
	Text   string `json:"text,omitempty"`
	Engine string `json:"engine,omitempty"`
	// Trivial は汎用のプリミティブ（ロック・mem/str・printk 等）。深追い不要の目印
	Trivial bool `json:"trivial,omitempty"`
	// Near は呼び出し元（file を渡したとき）と同じサブツリーにあること
	Near bool `json:"near,omitempty"`
	// Healed は索引の行番号が今のファイルとずれていて、索引が覚えている行の
	// テキストで探し直した行を返したこと。索引が古い印でもある
	Healed bool `json:"healed,omitempty"`
	// Sig と Doc は --info のときの、シグネチャ全体（マクロは #define 全体）と直前のコメント
	Sig string `json:"sig,omitempty"`
	Doc string `json:"doc,omitempty"`
	// Moved は索引の行がもう今のファイルに無く、行き先も1つに絞れなかったこと。
	// 行番号は索引のままなので、その行を読む前に確かめる
	Moved bool `json:"moved,omitempty"`
	// Scope は C++ の囲み（ctags の class: / namespace: / struct: の値。`ns::inner`）
	Scope string `json:"scope,omitempty"`
	// MadeBy は、この行が関数を書いた行ではなく、名前を引数にしたマクロの呼び出し
	// （`static DEF_SCSI_QCMD(f)`）で、関数はそのマクロの展開が作ること。マクロの名前
	MadeBy string `json:"made_by,omitempty"`
}

// DefResult は1つの名前の解決結果。
type DefResult struct {
	Word   string `json:"word"`
	Hits   []Def  `json:"hits"`
	Engine string `json:"engine,omitempty"`
	Hint   string `json:"hint,omitempty"`
}

// Definition は word の定義を gtags → ctags → rg の順に引く。
// 最初に何か返したエンジンで確定し、func > define > typedef > その他の順に並べる。
// file を渡すと、その近くにある定義を同じ種類の中で先にする。
// word は `name@file` で、そのファイルにある定義だけに絞れる。C++ の修飾名（`ns::foo`、
// `Class::method`、`::foo`）は最後の名前で引き、ctags の囲み（class: / namespace: / struct:）で絞る。
func (e *Engine) Definition(ctx context.Context, word, file, dir string) (DefResult, error) {
	res := DefResult{Word: word, Hits: []Def{}}
	word, onlyFile := splitQualified(word)
	// `SYSCALL_DEFINE3(madvise)` は識別子ではないが、システムコールの本体を指す
	if reSyscallMacro.MatchString(word) {
		word = "sys_" + reSyscallMacro.FindStringSubmatch(word)[2]
		if strings.HasPrefix(res.Word, "COMPAT_") {
			word = "compat_" + word
		}
	}
	q, ok := parseScoped(word)
	if !ok {
		res.Hint = "not an identifier: " + word
		if strings.Contains(word, "::") {
			res.Hint += " (qualified names take identifiers joined by ::; operators, templates and destructors are not supported)"
		}
		return res, nil
	}
	word = q.name
	scopes := e.newScopeFilter(q)
	scope, err := e.Dir(dir)
	if err != nil {
		return res, err
	}
	currentFile := e.Abs(file)

	gtagsUsable := search.GtagsInPath() && search.GtagsIndexed(e.Root)
	ctagsUsable := search.CtagsIndexed(e.Root)
	var order []string
	if gtagsUsable {
		order = append(order, "gtags")
	}
	if ctagsUsable {
		order = append(order, "ctags", "misread")
	}
	order = append(order, "rg")

	var hits []search.DefHit
	// raw は範囲で絞る前の、最後に何か返したエンジンの答え（範囲の外にだけあるときのヒント用）
	var raw []search.DefHit
	// dir と name@file の範囲はエンジンごとに掛ける。索引が範囲の外の定義だけを返したときに
	// そこで止めると、次のエンジンなら範囲の中で見つかる定義まで空になる
	inScope := func(hs []search.DefHit) []search.DefHit {
		if dir == "" && onlyFile == "" && !q.qualified {
			return hs
		}
		var out []search.DefHit
		for _, h := range hs {
			abs := e.Abs(h.File)
			if dir != "" && !underDir(abs, scope) {
				continue
			}
			if onlyFile != "" && !sameFile(e.Rel(abs), onlyFile) {
				continue
			}
			if q.qualified && !scopes.match(h) {
				continue
			}
			out = append(out, h)
		}
		return out
	}
	eng := ""
	gtagsAnswered := false
	for _, name := range order {
		switch name {
		case "gtags":
			h, err := search.GtagsFindDefinitions(ctx, word, e.Root)
			if err == nil {
				gtagsAnswered = true
				hits = e.dropMisreads(word, h)
			} else if ctx.Err() != nil {
				return res, ctx.Err() // 次のエンジンへ回すと、探せなかったものを「無い」と答える
			}
		case "ctags":
			h, err := search.CtagsFindDefinitionsCtx(ctx, word, e.Root)
			if err == nil {
				hits = e.dropMisreads(word, h)
			} else if ctx.Err() != nil {
				return res, ctx.Err()
			}
		case "misread":
			// `STACK_OF(X509) *f(...)` の f は、索引ではマクロの名前の関数になっている
			hits = e.misreadDefs(word)
			name = "ctags"
		case "rg":
			// gtags が索引を引けて空振りしたなら、索引に無いと確定してよい
			// （古い索引なら確定できない）。全域スキャンを省く
			if gtagsAnswered && !e.gtagsStale() &&
				(search.GtagsDefsPreloaded(e.Root) || search.GtagsQueriesDirect()) {
				continue
			}
			rgCtx, cancel := context.WithTimeout(ctx, defSearchTimeout)
			if currentFile != "" {
				hits, err = search.FindDefinitionsSmart(rgCtx, word, currentFile, e.Root, sourceGlob)
			} else {
				hits, err = search.FindDefinitions(rgCtx, word, scope, sourceGlob)
			}
			timedOut := len(hits) == 0 && rgCtx.Err() != nil && ctx.Err() == nil
			cancel()
			if err != nil && !timedOut {
				return res, err
			}
			if timedOut {
				res.Hint = "the text scan timed out; build an index (`ctrail index`) for a reliable answer"
			}
		}
		if len(hits) > 0 {
			raw = hits
		}
		hits = inScope(hits)
		eng = name
		if len(hits) > 0 {
			break
		}
	}
	// システムコールの別名（sys_madvise、__x64_sys_madvise）は SYSCALL_DEFINEn(madvise, ...) の本体
	syscallVia := ""
	if len(hits) == 0 && onlyFile == "" && !q.qualified {
		if sc := inScope(e.syscallDefs(word)); len(sc) > 0 {
			hits, eng = sc, "ctags"
			syscallVia = strings.TrimSpace(sc[0].Text)
		}
	}
	// 索引のどちらにも無くても、ソースにはあることがある（; の無いマクロの呼び出しの次の
	// 関数、マクロの呼び出しが作る関数）。索引の参照に出てくる行だけを読む（textdef.go）
	textFound := false
	if len(hits) == 0 && gtagsAnswered && ctx.Err() == nil {
		if th := inScope(e.textDefs(ctx, word)); len(th) > 0 {
			hits, raw, eng, textFound = th, th, "text", true
		}
	}
	res.Engine = eng

	// dir を渡したときは、索引の答えもその範囲に絞る
	drifted := ""
	for _, h := range hits {
		abs := e.Abs(h.File)
		d := Def{
			File:    e.Rel(abs),
			Line:    h.Line,
			Kind:    h.Kind,
			Text:    strings.TrimSpace(h.Text),
			Engine:  eng,
			Trivial: likelyTrivial(word, abs),
			Near:    inCallerSubtree(abs, currentFile),
			Scope:   h.Scope,
		}
		if textFound {
			d.MadeBy = macroMaking(d.Text, word)
		}
		// rg（とソースを読んだ答え）はファイルをその場で読むので、ずれるのは索引の答えだけ
		if eng != "rg" && eng != "text" {
			d.Line, d.Healed, d.Moved = healIndexLine(abs, h.Line, h.Text)
			if (d.Healed || d.Moved) && drifted == "" {
				drifted = d.File
			}
		}
		res.Hits = append(res.Hits, d)
	}
	sortDefs(res.Hits, e.Rel(currentFile))
	// `DEFINE_RUN_ONCE_STATIC(f) {` は、マクロを呼んで関数を書いた行。マクロの定義を先に出す
	if d, ok := funcLikeDefine(word, raw); ok && res.Hint == "" {
		made := 0
		for _, h := range hits {
			if macroMade(word, h) {
				made++
			}
		}
		if made > 0 {
			sort.SliceStable(res.Hits, func(i, j int) bool {
				return res.Hits[i].Kind == "define" && res.Hits[j].Kind != "define"
			})
			res.Hint = fmt.Sprintf("'%s' is a function-like macro (%s:%d); the %d func row(s) are functions written with it (%s(...) {), which the index files under the macro's name",
				word, e.Rel(e.Abs(d.File)), d.Line, made, word)
		}
	}
	if syscallVia != "" && res.Hint == "" {
		if i := strings.Index(syscallVia, ","); i > 0 {
			syscallVia = syscallVia[:i] + ", ...)"
		}
		res.Hint = "'" + word + "' is the system call written as " + syscallVia + "; its name is pasted together by the macro"
	}
	if textFound && res.Hint == "" {
		res.Hint = "the indexes miss '" + word + "' (often a macro call with no ';' just above it); found by reading the source"
		for _, h := range res.Hits {
			if h.MadeBy != "" {
				res.Hint = fmt.Sprintf("'%s' is made by the macro %s at %s:%d; `expand %s:%d` shows the code it makes",
					word, h.MadeBy, h.File, h.Line, h.File, h.Line)
				break
			}
		}
	}
	if len(res.Hits) == 0 && res.Hint == "" {
		res.Hint = e.definitionEmptyHint(word)
		if onlyFile != "" && len(raw) > 0 {
			res.Hint = "'" + word + "' is defined, but not in a file matching " + onlyFile
		}
		if q.qualified && len(raw) > 0 {
			res.Hint = "'" + word + "' is defined, but none of its definitions is seen in the scope " + q.scopeText()
			if !search.CtagsIndexed(e.Root) {
				res.Hint += " (the scope of a definition is read from the ctags index; build it with `ctrail index`)"
			}
		}
	}
	if drifted != "" && res.Hint == "" {
		res.Hint = drifted + " changed after it was indexed; lines marked healed were found again by their text, and lines marked moved? no longer match"
	}
	return res, nil
}

// healIndexLine は索引の行番号を今のファイルに合わせる。索引が覚えている行の
// テキストと一致する行がちょうど1つなら、そこへ動かす（healed）。
// 行が合わず、行き先も1つに絞れなければ索引の値のまま返し、moved を立てる。
// 定義の行は body・callees・path の起点になるので、ずれたまま渡すと
// 別の関数を黙って読むことになる。
func healIndexLine(file string, line int, text string) (to int, healed, moved bool) {
	key := search.AnchorKey(text)
	// 行番号の無いヒット（0 以下）は照らす行が無いので、そのまま返す
	if line < 1 || !search.UsableAnchor(key) {
		return line, false, false
	}
	lines, err := search.CachedLines(file)
	if err != nil {
		return line, false, false
	}
	// ctags は #define などの行を頭だけ（`/^#define ereport_domain(/`）で覚える。索引の行が
	// その頭で始まっていれば合っている（同じ名前の #define が 2 つあると、名前で探し直せない）
	if line <= len(lines) && strings.HasPrefix(search.AnchorKey(lines[line-1]), key) {
		return line, false, false
	}
	to = search.HealLineIn(lines, line, key)
	if to != line {
		return to, true, false
	}
	if line > len(lines) || search.AnchorKey(lines[line-1]) != key {
		return line, false, true
	}
	return line, false, false
}

// relocateByName は、索引の行が今のファイルに無い（moved）定義を、そのファイルの中から
// 名前で探し直す。関数は関数の範囲、マクロは #define の行で、同じ名前がちょうど1つの
// ときだけその行を返す。見つからない・割れているときは ok=false（その行を読ませない）。
func relocateByName(file, name, kind string) (int, bool) {
	lines, err := search.CachedLines(file)
	if err != nil {
		return 0, false
	}
	found, to := 0, 0
	if kind == "define" {
		re := regexp.MustCompile(`^\s*#\s*define\s+` + regexp.QuoteMeta(name) + `\b`)
		for i, l := range lines {
			if re.MatchString(l) {
				found++
				to = i + 1
			}
		}
	} else {
		for _, fr := range search.CachedFunctionRanges(file) {
			if fr.Name == name && !fr.Table {
				found++
				to = fr.Start
			}
		}
	}
	if found != 1 {
		return 0, false
	}
	return to, true
}

// indexLine は索引のヒット h の行を今のファイルで確かめた行を返す。行のテキストで
// 探し直せなければ名前で探し直し、それでも見つからなければ ok=false。
// 索引の行をそのまま起点にすると、そこに入った別の関数やマクロを黙って読むことになる。
func indexLine(abs, name string, h search.DefHit) (int, bool) {
	line, _, moved := healIndexLine(abs, h.Line, h.Text)
	if !moved {
		return line, true
	}
	return relocateByName(abs, name, h.Kind)
}

func underDir(file, dir string) bool { return search.PathUnder(file, dir) }

// sortDefs は種類（func > define > typedef > その他）、近さ、.c/.h の順に並べる。
// 索引の生の順はエンジン次第で、enum の値が先頭に来ると読む側が違う行を拾う。
func sortDefs(hits []Def, callerFile string) {
	sort.SliceStable(hits, func(i, j int) bool {
		ki, kj := kindRankScore(hits[i].Kind), kindRankScore(hits[j].Kind)
		if ki != kj {
			return ki > kj
		}
		return rankDef(hits[i].Kind, hits[i].File, callerFile) > rankDef(hits[j].Kind, hits[j].File, callerFile)
	})
}

// definitionEmptyHint は 0 件のときに「なぜ見つからなかったか」を返す。
// マクロなのか、索引が無いのか、本当に無いのかを読む側が区別できるように。
func (e *Engine) definitionEmptyHint(word string) string {
	// 空振りのときだけ表が要るので、ここで読み込みを待つ（サイドカーがあれば速い）
	macros := search.CtagsMacroWait(e.Root, macroWaitBudget)
	if macros.Ready {
		names := macros.Symbols.Macros
		if i := sort.SearchStrings(names, word); i < len(names) && names[i] == word {
			return "ctags has '" + word + "' as a #define/enum constant but without a line number; rebuild with `ctrail index`, or search for the #define"
		}
	}
	if search.GtagsIndexed(e.Root) && !e.gtagsStale() &&
		(search.GtagsDefsPreloaded(e.Root) || search.GtagsQueriesDirect()) {
		// 索引が新しいので、無いと確定してよい（全域のテキスト走査も省いた）。
		// 「索引を更新して」とは言わず、近い名前を示す
		return e.unknownNameHint(word, "symbol", nil)
	}
	if !search.CtagsIndexed(e.Root) && !search.GtagsIndexed(e.Root) {
		return "this tree has no ctags/gtags index, so only the text heuristics ran; `ctrail index` can surface more"
	}
	return e.unknownNameHint(word, "symbol", nil)
}

// DefinitionAt は file の line 行で見えている word の定義を返す。その関数の引数か
// ローカル変数なら、その宣言（C では外の同名の関数や変数を隠す）。そうでなければ
// 同じファイルの定義（static）を先に、ほかを近い順に。
func (e *Engine) DefinitionAt(ctx context.Context, word, file string, line int) (DefResult, error) {
	abs := e.Abs(file)
	sc := scopeAt(abs, line)
	{
		if dl, param := sc.visibleDecl(word, line); dl > 0 {
			kind, what := "local", "a local variable"
			if param {
				kind, what = "param", "a parameter"
			}
			fn := ""
			for _, fr := range search.FunctionRanges(sc.lines) {
				if fr.Start == sc.start {
					fn = fr.Name
				}
			}
			return DefResult{Word: word, Engine: "scope", Hits: []Def{{
				File: e.Rel(abs), Line: dl, Kind: kind, Text: strings.TrimSpace(sc.lines[dl-1]), Engine: "scope",
			}}, Hint: "'" + word + "' at " + e.Rel(abs) + ":" + strconv.Itoa(line) + " is " + what + " of " + fn + "; it hides any function or global of the same name"}, nil
		}
	}
	r, err := e.Definition(ctx, word, file, "")
	if err != nil {
		return r, err
	}
	rel := e.Rel(abs)
	sort.SliceStable(r.Hits, func(i, j int) bool {
		return sameFile(r.Hits[i].File, rel) && !sameFile(r.Hits[j].File, rel)
	})
	return r, nil
}

// AddInfo は定義の一覧にシグネチャと直前のコメントを付ける（def --info）。
func (e *Engine) AddInfo(rs []DefResult) {
	for i := range rs {
		for j := range rs[i].Hits {
			h := &rs[i].Hits[j]
			if h.Kind == "func" || h.Kind == "define" {
				h.Sig, h.Doc = signatureAt(e.Abs(h.File), h.Line, h.Kind)
			}
		}
	}
}

// Definitions は複数の名前をまとめて解決する。1つが失敗しても全体は落とさない。
func (e *Engine) Definitions(ctx context.Context, words []string, file, dir string) []DefResult {
	out := make([]DefResult, len(words))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, w := range words {
		wg.Add(1)
		go func(i int, w string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r, err := e.Definition(ctx, w, file, dir)
			if err != nil {
				r = DefResult{Word: w, Hits: []Def{}, Hint: err.Error()}
			}
			out[i] = r
		}(i, w)
	}
	wg.Wait()
	return out
}

// NotFoundError は名前の定義が見つからないこと（探せなかったのではなく、無かった）。
// コマンドラインは、これを「無い」という答え（終了コード 0）として出す。
type NotFoundError struct {
	Word string
	Hint string // 近い名前など
}

func (n *NotFoundError) Error() string {
	msg := "no definition found for '" + n.Word + "'"
	if n.Hint != "" {
		msg += ": " + n.Hint
	}
	return msg
}

// ResolveFunc は名前を「読むべき1つの定義」に解決する。関数の定義を優先し、
// 候補が割れていれば候補を添えたエラーを返す（file と line で選び直してもらう）。
func (e *Engine) ResolveFunc(ctx context.Context, word string) (Loc, error) {
	r, err := e.Definition(ctx, word, "", "")
	if err != nil {
		return Loc{}, err
	}
	var funcs []Def
	for _, h := range r.Hits {
		if h.Kind == "func" {
			funcs = append(funcs, h)
		}
	}
	src := funcs
	if len(src) == 0 {
		src = r.Hits
	}
	// マクロの呼び出しが作る関数には、読める本体が無い（その行を囲む範囲は別の関数）
	if len(funcs) == 0 && len(src) > 0 && src[0].Kind == kindMacroUse {
		return Loc{}, errors.New("'" + word + "' has no body in the source: " + r.Hint)
	}
	if len(src) == 0 {
		return Loc{}, &NotFoundError{Word: word, Hint: r.Hint}
	}
	// 索引の行がもう今のファイルに無い候補（moved）は、名前で探し直せたものだけを残す。
	// その行を読むと別の関数の本体・呼び先を黙って返すことになるので、確かめられない
	// 位置は起点にしない
	name, _ := splitQualified(word)
	var lost []Def
	kept := src[:0:0]
	for _, h := range src {
		if h.Moved {
			line, ok := relocateByName(e.Abs(h.File), name, h.Kind)
			if !ok {
				lost = append(lost, h)
				continue
			}
			h.Line, h.Moved, h.Healed = line, false, true
		}
		kept = append(kept, h)
	}
	src = kept
	if len(src) == 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "'%s' is no longer where the index says:", word)
		for _, h := range lost {
			fmt.Fprintf(&b, " %s:%d", h.File, h.Line)
		}
		b.WriteString("; the file changed after it was indexed and no longer defines it there. Update the index (`ctrail index --update`), or pass file and line")
		return Loc{}, errors.New(b.String())
	}
	if len(src) > 1 {
		var b strings.Builder
		fmt.Fprintf(&b, "'%s' is ambiguous (%d definitions); pass NAME@FILE, or file and line. Candidates:", word, len(src))
		for i, h := range src {
			if i == 8 {
				fmt.Fprintf(&b, "\n  ... %d more", len(src)-i)
				break
			}
			fmt.Fprintf(&b, "\n  %s:%d [%s]", h.File, h.Line, h.Kind)
		}
		return Loc{}, errors.New(b.String())
	}
	return Loc{File: src[0].File, Line: src[0].Line}, nil
}

// SymbolMatch はシンボル名の検索結果の1件。
type SymbolMatch struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text,omitempty"`
}

type SymbolSearchResult struct {
	Pattern   string        `json:"pattern"`
	Symbols   []SymbolMatch `json:"symbols"`
	Truncated bool          `json:"truncated,omitempty"`
	Hint      string        `json:"hint,omitempty"`
}

// SymbolSearch はシンボル名を正規表現で探す（ctags の索引が前提）。
// 正確な名前が分からないときに候補を1回で並べるためのもの。
func (e *Engine) SymbolSearch(ctx context.Context, pattern, kind string, caseSensitive bool, limit int, path string) (SymbolSearchResult, error) {
	res := SymbolSearchResult{Pattern: pattern, Symbols: []SymbolMatch{}}
	if _, err := regexp.Compile(pattern); err != nil {
		return res, fmt.Errorf("invalid pattern: %w", err)
	}
	if !search.CtagsIndexed(e.Root) {
		res.Hint = "no ctags index (tags) for this root; run `ctrail index` first"
		return res, nil
	}
	if limit < 1 {
		limit = 50
	} else if limit > SymMaxLimit {
		limit = SymMaxLimit
	}
	hits, truncated, err := search.CtagsSearchSymbolNames(ctx, pattern, e.Root, kind, caseSensitive, limit, path)
	if err != nil {
		return res, err
	}
	for _, h := range hits {
		res.Symbols = append(res.Symbols, SymbolMatch{
			Name: h.Name, Kind: h.Kind, File: e.Rel(h.File), Line: h.Line, Text: strings.TrimSpace(h.Text),
		})
	}
	res.Truncated = truncated
	return res, nil
}
