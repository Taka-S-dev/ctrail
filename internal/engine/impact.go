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

const (
	impactDefaultDepth = 3
	impactMaxDepth     = 6
	impactDefaultLimit = 200
	impactTimeBudget   = 60 * time.Second
)

type ImpactOptions struct {
	Word  string
	Depth int
	Dir   string
	Limit int // 辿る関数の数の上限
	// Type を渡すと、Word をその struct のメンバーとして使う所だけから始める
	Type string
}

// ImpactFunc は影響が届く関数の1件。
type ImpactFunc struct {
	Func     string `json:"func"`
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`      // 関数の定義行
	Via      string `json:"via"`                 // この関数が呼んでいる（または使っている）もの
	CallLine int    `json:"call_line,omitempty"` // その行
	Uses     int    `json:"uses,omitempty"`      // 関数でない名前を何か所で使っているか（1段目のみ）
	Entry    bool   `json:"entry,omitempty"`     // これを呼んでいる所が見つからない（外からの入口かもしれない）
	// Table は関数ではなく、関数ポインタの表（初期化子で Via を持つ変数）。
	// 表を使っている所を名前で辿るので、表を通した呼び出しも1段先まで追える
	Table bool  `json:"table,omitempty"`
	Cond  *Cond `json:"cond,omitempty"` // 呼び出し（使用）の行を囲む #if
	// Slot は、Table のとき、関数が入っている構造体の型とメンバー
	Slot *Slot `json:"slot,omitempty"`
	// PointerOnly は呼び出し元が関数ポインタの登録しか見つからないこと。
	// 直接の呼び出しは無いので、ここから先は表を通した呼び出しを手で追う
	PointerOnly bool `json:"pointer_only,omitempty"`
	// How は Via との関係が呼び出しでないときの言い方（"uses" / "stores" /
	// "takes the address of" / "passes" / "returns"、表のメンバーを通した呼び出しは
	// "calls ->m of"）。空なら呼び出し
	How string `json:"how,omitempty"`
}

type ImpactLevel struct {
	Depth int          `json:"depth"`
	Funcs []ImpactFunc `json:"funcs"`
}

// Registration は関数ポインタの表などで名前を渡している所。そこから先は文字では辿れない。
type Registration struct {
	Name string `json:"name"`
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text,omitempty"`
}

type DirCount struct {
	Dir   string `json:"dir"`
	Funcs int    `json:"funcs"`
}

type ImpactResult struct {
	Word          string         `json:"word"`
	Kind          string         `json:"kind"` // 一番それらしい定義の種類。見つからなければ空
	Defs          []Loc          `json:"defs"`
	Levels        []ImpactLevel  `json:"levels"`
	Total         int            `json:"total_funcs"`
	Registrations []Registration `json:"registrations,omitempty"`
	Entries       []string       `json:"entries,omitempty"`
	ByDir         []DirCount     `json:"by_dir,omitempty"`
	FileScope     []string       `json:"file_scope,omitempty"` // 関数の外での使用（初期化子・マクロ定義など）
	Truncated     bool           `json:"truncated,omitempty"`
	// Struct は --type で絞った struct
	Struct string `json:"struct,omitempty"`
	// Untyped は --type のとき、受け手の型を辿れずに辿らなかった使用の数（その struct の
	// メンバーかもしれない）。UntypedAt はその場所（上限まで）
	Untyped   int      `json:"untyped,omitempty"`
	UntypedAt []string `json:"untyped_at,omitempty"`
	// Dropped は名前は合うが、別のファイルにある同名の定義（static）に届く呼び出しとして外した数
	Dropped int `json:"dropped,omitempty"`
	// CompiledOut はビルドの設定で切れているとして落とした行の数（only-built）
	CompiledOut int `json:"compiled_out,omitempty"`
	// MemberUnsure は表のメンバーを通す呼び出しのうち、受け手の型が読めずに辿らなかった数
	MemberUnsure int `json:"member_unsure,omitempty"`
	// TableNotes は、関数が入っている表について、辿らなかった使用と、呼ぶ所が無かった
	// メンバー（表ごと）
	TableNotes []TableNote `json:"table_notes,omitempty"`
	Hint       string      `json:"hint,omitempty"`
}

// TableNote は、関数の入っている表 1 つについて、impact が辿らなかったもの。
//
// 表の要素（`smgrsw[i].smgr_exists(...)`）を通して呼ぶ所のうち、関数の入っていない
// メンバーを呼ぶものは関数に届かないので辿らない。表の名前だけの使用（アドレスを取る、
// 比べる、要素数を数える、渡す）も呼び出しではない。その先でメンバーを通して呼ぶ所は、
// メンバーの型で探している（membercall.go）。黙って落とさず、数と場所を残す。
type TableNote struct {
	Table string `json:"table"`
	File  string `json:"file"`
	Line  int    `json:"line,omitempty"`
	// Members は関数が入っているメンバー（"struct.member"）。この呼び出しだけを辿った
	Members []string `json:"members"`
	// OtherMembers は表の別のメンバーを通す使用の数（関数に届かない）
	OtherMembers int `json:"other_members,omitempty"`
	// Other は表の名前だけの使用の数。OtherAt はその場所（上限まで）
	Other   int      `json:"other,omitempty"`
	OtherAt []string `json:"other_at,omitempty"`
	// NoCalls は、ツリーのどこにもそのメンバーを通して呼ぶ所が無かったメンバー。
	// 呼ぶ所はツリーの外か、型の読めない受け手から（MemberUnsure）
	NoCalls []string `json:"no_calls,omitempty"`
}

// Impact は名前を変えたときに影響が届きうる関数を、段ごとに並べる。
//
// 関数なら呼び出し元を上へ辿る。マクロ・変数・型・メンバーなら、まず使っている
// 関数を集め（参照を関数ごとにまとめる）、そこから呼び出し元を辿る。
// 関数ポインタの表に名前を渡している所は Registrations に分けて返す。そこから
// 先は文字の検索では追えないので、見落としの出やすい場所として示す。
func (e *Engine) Impact(ctx context.Context, o ImpactOptions) (ImpactResult, error) {
	// 取り込みの閉包の印は、この問い合わせの中では 1 回だけ確かめる（visibility.go）
	ctx = withVisScope(ctx)
	res := ImpactResult{Word: o.Word, Defs: []Loc{}, Levels: []ImpactLevel{}}
	// `name@file` は、同じ名前のうちそのファイルの定義の影響だけを見る
	word, defFile := splitQualified(o.Word)
	if !reIdentifier.MatchString(word) {
		return res, errors.New("pass an identifier (function, macro, variable, type or member)")
	}
	depth := o.Depth
	if depth <= 0 {
		depth = impactDefaultDepth
	}
	depth = clamp(depth, 1, impactMaxDepth)
	limit := o.Limit
	if limit <= 0 {
		limit = impactDefaultLimit
	}
	deadline := time.Now().Add(impactTimeBudget)
	over := func() bool { return time.Now().After(deadline) || ctx.Err() != nil }

	def, err := e.Definition(ctx, o.Word, "", o.Dir)
	if err != nil {
		return res, err
	}
	isFunc := false
	for _, h := range def.Hits {
		res.Defs = append(res.Defs, Loc{File: h.File, Line: h.Line})
		if h.Kind == "func" {
			isFunc = true
		}
	}
	if len(def.Hits) > 0 {
		res.Kind = def.Hits[0].Kind
	}
	// 索引のどこにも無い名前（定義も参照も無い）は、辿る物が無いのですぐ答える。
	// 呼び出し元の検索とラッパーマクロの検索に何秒も使ってから 0 件と言わない
	if len(def.Hits) == 0 {
		if missing, ok := e.noSuchName(ctx, word, o.Type, &res); ok {
			res.Levels = append(res.Levels, ImpactLevel{Depth: 1, Funcs: []ImpactFunc{}})
			res.Hint = missing
			return res, nil
		}
	}

	// 関数は（名前, 定義のファイル）で数える。別のファイルの同名の static は別物
	visited := map[string]bool{word + "@" + defFile: true}
	var level []ImpactFunc
	var regSeen = map[string]bool{}
	addReg := func(name string, s search.CallSite) {
		key := s.File + ":" + strconv.Itoa(s.CallLine)
		if regSeen[key] {
			return
		}
		regSeen[key] = true
		res.Registrations = append(res.Registrations, Registration{Name: name, File: e.Rel(s.File), Line: s.CallLine, Text: strings.TrimSpace(s.Text)})
	}
	tw := newTableWalk(e, o.Dir, visited, addReg)

	// 1段目: 直接の利用者
	if isFunc || len(def.Hits) == 0 {
		sites, _, truncated, dropped, err := e.callerSitesOf(ctx, word, defFile, o.Dir, "")
		if err != nil {
			return res, err
		}
		res.Dropped += dropped
		// 本体で呼んでいるマクロ（ラッパー）越しの呼び出し元。直接が少ないときだけ（callers と同じ）
		if len(sites) < macroCallersBelow {
			ms, mvia, _ := e.macroCallerSites(ctx, word, o.Dir, "")
			for k, s := range ms {
				if e.onlyBuilt(ctx) && e.compiledOut(ctx, s.File, s.CallLine) {
					countDropped(ctx, 1)
					continue
				}
				s.Text = s.Text + "  /* via macro " + mvia[k] + " */"
				sites = append(sites, s)
			}
		}
		res.Truncated = res.Truncated || truncated
		level = tw.fromSites(word, sites, false)
	} else {
		// 関数名だけでまとめると、別のファイルの同名関数が1つに潰れる。
		// 参照を直接引いて (関数, ファイル) ごとに数える
		scope, err := e.Dir(o.Dir)
		if err != nil {
			return res, err
		}
		sites, _, truncated, err := search.FindRefSites(ctx, search.RefQuery{
			Word: word, Root: e.Root, Scope: scope, Limit: 20000,
		})
		if err != nil {
			return res, err
		}
		res.Truncated = res.Truncated || truncated
		// メンバーの名前は何十もの struct にあるので、--type ならその struct の分だけ
		if o.Type != "" {
			owner := o.Type
			if ow, _, ok := search.StructMembers(e.Root, o.Type); ok {
				owner = ow
			}
			res.Struct = owner
			kept := sites[:0:0]
			for _, s := range sites {
				switch e.refOfType(s.File, s.CallLine, s.Text, word, owner, useAny) {
				case typeMatch:
					kept = append(kept, s)
				case typeUnsure:
					// 型が分からない使用は辿らないが、数えて場所を出す（黙って落とさない）
					res.Untyped++
					if len(res.UntypedAt) < 30 {
						res.UntypedAt = append(res.UntypedAt, e.Rel(s.File)+":"+strconv.Itoa(s.CallLine)+"  "+strings.TrimSpace(s.Text))
					}
				}
			}
			sites = kept
		}
		sites = e.dropCompiledOut(ctx, sites)
		idx := map[string]int{}
		for _, s := range sites {
			if s.Func == "" {
				// 関数の外での使用（初期化子・マクロの定義・宣言など）
				if len(res.FileScope) < 30 {
					res.FileScope = append(res.FileScope, e.Rel(s.File)+":"+strconv.Itoa(s.CallLine)+"  "+strings.TrimSpace(s.Text))
				}
				continue
			}
			key := s.Func + "@" + s.File
			if i, ok := idx[key]; ok {
				level[i].Uses++
				continue
			}
			idx[key] = len(level)
			visited[s.Func+"@"+e.Rel(s.File)] = true
			level = append(level, ImpactFunc{Func: s.Func, File: e.Rel(s.File), Line: s.Line, Via: word, CallLine: s.CallLine, Uses: 1, Table: s.Table})
		}
	}
	lookCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	// 表は呼ばれる物ではないので段に数えない。表に届いたら同じ段の中で、表を名前で使う所と
	// 表のメンバーを通して呼ぶ所まで進める
	level = tw.expand(lookCtx, level)
	sortImpact(level)
	stopped := ""
	if len(level) > limit {
		level = level[:limit]
		res.Truncated, stopped = true, fmt.Sprintf("reached --limit %d functions", limit)
	}
	res.Levels = append(res.Levels, ImpactLevel{Depth: 1, Funcs: level})
	res.Total = len(level)

	// 2段目から: 呼び出し元を上へ
	if stopped != "" {
		depth = 1
	}
	for d := 2; d <= depth && len(level) > 0; d++ {
		// 1段ぶんの呼び出し元をまとめて並列に引く（1照会に数百 ms かかる）。
		// まとめるのは元の順で行い、結果の並びを毎回同じにする
		// 表はもう同じ段の中で辿ってあるので、ここでは関数だけを引く
		var ask []ImpactFunc
		var at []int
		for i := range level {
			if !level[i].Table {
				ask = append(ask, level[i])
				at = append(at, i)
			}
		}
		found := make([]siteLookup, len(level))
		for k, fs := range e.callerSitesMany(lookCtx, ask, o.Dir) {
			found[at[k]] = fs
		}
		var next []ImpactFunc
		for i := range level {
			if level[i].Table {
				continue
			}
			if res.Total+len(next) >= limit {
				res.Truncated, stopped = true, fmt.Sprintf("reached --limit %d functions", limit)
				break
			}
			if over() {
				res.Truncated, stopped = true, "ran out of time (60s)"
				break
			}
			f := &level[i]
			fs := found[i]
			if fs.err != nil {
				continue
			}
			sites := fs.sites
			res.Truncated = res.Truncated || fs.truncated
			res.Dropped += fs.dropped
			if len(sites) == 0 {
				f.Entry = true
				continue
			}
			direct := false
			for _, s := range sites {
				if s.Func != "" && !s.Table && !s.Indirect {
					direct = true
					break
				}
			}
			f.PointerOnly = !direct
			next = append(next, tw.fromSites(f.Func, sites, false)...)
		}
		next = tw.expand(lookCtx, next)
		// 呼び出し元の多い関数 1 つで上限を大きく越えないよう、ここでも切る
		if room := limit - res.Total; len(next) > room {
			next = next[:max(room, 0)]
			res.Truncated, stopped = true, fmt.Sprintf("reached --limit %d functions", limit)
		}
		res.Total += len(next)
		if res.Truncated {
			if len(next) > 0 {
				sortImpact(next)
				res.Levels = append(res.Levels, ImpactLevel{Depth: d, Funcs: next})
			}
			break
		}
		if len(next) == 0 {
			break
		}
		sortImpact(next)
		res.Levels = append(res.Levels, ImpactLevel{Depth: d, Funcs: next})
		level = res.Levels[len(res.Levels)-1].Funcs
	}

	res.Truncated = res.Truncated || tw.truncated
	res.Dropped += tw.dropped
	for _, n := range tw.unsure {
		res.MemberUnsure += n
	}
	res.TableNotes = tw.tableNotes()

	// 入口と、ディレクトリごとの数
	dirs := map[string]int{}
	for li := range res.Levels {
		for _, f := range res.Levels[li].Funcs {
			if f.Entry {
				res.Entries = append(res.Entries, f.Func)
			}
			dirs[topDirs(f.File, 2)]++
		}
	}
	for d, n := range dirs {
		res.ByDir = append(res.ByDir, DirCount{Dir: d, Funcs: n})
	}
	sort.Slice(res.ByDir, func(i, j int) bool {
		if res.ByDir[i].Funcs != res.ByDir[j].Funcs {
			return res.ByDir[i].Funcs > res.ByDir[j].Funcs
		}
		return res.ByDir[i].Dir < res.ByDir[j].Dir
	})
	if len(res.ByDir) > 15 {
		res.ByDir = res.ByDir[:15]
	}

	switch {
	case res.Truncated:
		if stopped == "" {
			stopped = "a caller list was capped by the text-scan fallback"
		}
		res.Hint = "stopped early (" + stopped + "), so this is a lower bound; narrow with --dir, lower --depth or raise --limit"
	case len(res.Registrations) > 0 || res.Tables() > 0:
		res.Hint = "some uses go through function pointers; a table that holds the function is followed through calls to the member that holds it (found by member type), but calls through a copy of the pointer kept elsewhere are not visible, so check those places by hand"
	case len(def.Hits) == 0:
		res.Hint = "no definition found; the callers were looked up by name only. " + def.Hint
	}
	e.noteImpact(ctx, &res)
	e.impactNameLines(res.Levels)
	res.CompiledOut = droppedBuilt(ctx)
	return res, nil
}

// Tables は段の中にある関数ポインタの表の数（Total に含まれる）。
func (r ImpactResult) Tables() int {
	n := 0
	for _, lv := range r.Levels {
		for _, f := range lv.Funcs {
			if f.Table {
				n++
			}
		}
	}
	return n
}

type siteLookup struct {
	sites     []search.CallSite
	truncated bool
	dropped   int
	err       error
}

// callerSitesMany は関数の並びそれぞれの呼び出し元を、8 本まで並列に引く。
// ctx が切れたものは err を持って返る。
func (e *Engine) callerSitesMany(ctx context.Context, fs []ImpactFunc, dir string) []siteLookup {
	out := make([]siteLookup, len(fs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range fs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				out[i].err = ctx.Err()
				return
			}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				out[i].err = ctx.Err()
				return
			}
			// 上の段の関数は、見つけたファイルで定義されている。同名の static を混ぜない
			sites, _, truncated, dropped, err := e.callerSitesOf(ctx, fs[i].Func, fs[i].File, dir, "")
			out[i] = siteLookup{sites: sites, truncated: truncated, dropped: dropped, err: err}
		}(i)
	}
	wg.Wait()
	return out
}

// tableWalk は impact の 1 回の問い合わせの中で、関数ポインタの表を辿った跡を持つ。
//
// 表は 1 つの行として段に出すが、同じ表に別のメンバーから届くこともある
// （heap_insert は .tuple_insert と .tuple_insert_speculative の 2 つに入っている）。
// 表の行を (名前, ファイル) で 1 つにまとめても、届いたメンバーは全部控え、それぞれの
// メンバーを通して呼ぶ所を辿る。表は呼ばれる物ではないので段には数えず、表に届いた段の
// 中で、表を名前で使う所とメンバーを通して呼ぶ所まで進める。
type tableWalk struct {
	e       *Engine
	dir     string
	visited map[string]bool
	addReg  func(string, search.CallSite)
	// pending はまだ辿っていない (表, メンバー)
	pending []tableSlotHit
	// named は名前で使う所をもう引いた表、slotDone はもう辿った (表, メンバー)
	named    map[string]bool
	slotDone map[string]bool
	// members はメンバーを通して呼ぶ所の検索（型とメンバーと表ごと。受け手が別の表
	// そのものの呼び出しは表ごとに外す）
	members map[memberKey]memberLookup
	// unsure は受け手の型が読めなかった呼び出しの数（型とメンバーごと。表を問わず同じ数）
	unsure map[Slot]int
	// held は表（名前@ファイル）ごとの、関数が入っているメンバー。notes は辿らなかったものの控え
	held  map[string]map[string]bool
	notes map[string]*TableNote
	order []string

	truncated bool
	dropped   int
}

type memberKey struct {
	slot  Slot
	table string
}

type tableSlotHit struct {
	table string // 表の名前
	file  string // 表のあるファイル（root からの相対）
	slot  Slot
}

type memberLookup struct {
	sites  []search.CallSite
	unsure int
}

// tableWalkRounds は表から表へ（表を要素に持つ表）進む回数の上限。
const tableWalkRounds = 4

func newTableWalk(e *Engine, dir string, visited map[string]bool, addReg func(string, search.CallSite)) *tableWalk {
	return &tableWalk{e: e, dir: dir, visited: visited, addReg: addReg,
		named: map[string]bool{}, slotDone: map[string]bool{}, members: map[memberKey]memberLookup{}, unsure: map[Slot]int{},
		held: map[string]map[string]bool{}, notes: map[string]*TableNote{}}
}

// fromSites は呼び出し元の一覧から、まだ見ていない関数を1段分にする。
// 関数の外の登録（関数ポインタの表）は addReg に回す。viaTable は via が関数ポインタの
// 表であること。表を名前で使う所（`OSSL_NELEM(ext_defs)`）はそのまま段として辿って
// いるので、「辿っていない登録」には数えない。
// 表に入っている所は、表をもう見ていても、入っているメンバーを控える（expand で辿る）。
func (w *tableWalk) fromSites(via string, sites []search.CallSite, viaTable bool) []ImpactFunc {
	e := w.e
	var out []ImpactFunc
	for _, s := range sites {
		if s.Func == "" {
			if !viaTable {
				w.addReg(via, s)
			}
			continue
		}
		// 表に入っている分は段の中に表として出すので、登録の一覧には重ねない
		if s.Indirect && !s.Table && !viaTable {
			w.addReg(via, s)
		}
		var slots []Slot
		if s.Table && !viaTable {
			// 表の中の via のある行（同じ表に何度も入っていれば、その行ごと）のメンバー
			for _, l := range append([]int{s.CallLine}, s.More...) {
				if slot, ok := e.tableSlot(s.File, s.Line, l, via); ok {
					slots = append(slots, slot)
					w.pending = append(w.pending, tableSlotHit{table: s.Func, file: e.Rel(s.File), slot: slot})
					w.hold(s.Func, e.Rel(s.File), s.Line, slot)
				}
			}
		}
		key := s.Func + "@" + e.Rel(s.File)
		if w.visited[key] {
			continue
		}
		w.visited[key] = true
		f := ImpactFunc{Func: s.Func, File: e.Rel(s.File), Line: s.Line, Via: via, CallLine: s.CallLine, Table: s.Table}
		switch {
		case viaTable && !s.Table:
			// 表は呼ばれる物ではない。要素数・添字・別名への代入はどれも表の使用
			f.How = "uses"
		case s.Indirect && !s.Table:
			f.How = useVerb(e.codeLine(s.File, s.CallLine, s.Text), via)
		}
		if len(slots) > 0 {
			f.Slot = &slots[0]
		}
		out = append(out, f)
	}
	return out
}

// expand は段 level の中の表を、同じ段の中で辿る: 新しく出た表は名前で使う所を、
// 控えたメンバーはそのメンバーを通して呼ぶ所を引き、届いた関数を段に足す。
func (w *tableWalk) expand(ctx context.Context, level []ImpactFunc) []ImpactFunc {
	type job struct {
		table ImpactFunc   // 名前で使う所を引く表
		hit   tableSlotHit // メンバーを通して呼ぶ所を引く (表, メンバー)
		named bool
	}
	for round := 0; round < tableWalkRounds; round++ {
		var jobs []job
		for _, f := range level {
			k := f.Func + "@" + f.File
			if f.Table && !w.named[k] {
				w.named[k] = true
				jobs = append(jobs, job{table: f, named: true})
			}
		}
		for _, h := range w.pending {
			k := h.table + "@" + h.file + "|" + h.slot.Struct + "." + h.slot.Member
			if !w.slotDone[k] {
				w.slotDone[k] = true
				jobs = append(jobs, job{hit: h})
			}
		}
		w.pending = nil
		if len(jobs) == 0 || ctx.Err() != nil {
			if len(jobs) > 0 {
				w.truncated = true
			}
			break
		}
		// 検索は並列に。メンバーの検索は型とメンバーで同じなら 1 回にまとめる
		named := make([]siteLookup, len(jobs))
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		asked := map[memberKey]bool{}
		// ループは w.members を読むので、ゴルーチンは別の map に書き、待ってから移す
		fresh := map[memberKey]memberLookup{}
		for i, j := range jobs {
			if !j.named {
				mk := memberKey{j.hit.slot, j.hit.table}
				if _, ok := w.members[mk]; !ok && !asked[mk] {
					asked[mk] = true
					wg.Add(1)
					go func(mk memberKey) {
						defer wg.Done()
						sem <- struct{}{}
						defer func() { <-sem }()
						ms, unsure := w.e.memberCallSites(ctx, mk.slot, mk.table)
						ms = w.e.dropCompiledOut(ctx, ms)
						mu.Lock()
						fresh[mk] = memberLookup{sites: ms, unsure: unsure}
						mu.Unlock()
					}(mk)
				}
				continue
			}
			wg.Add(1)
			go func(i int, t ImpactFunc) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				sites, _, truncated, dropped, err := w.e.callerSitesOf(ctx, t.Func, t.File, w.dir, "")
				named[i] = siteLookup{sites: sites, truncated: truncated, dropped: dropped, err: err}
			}(i, j.table)
		}
		wg.Wait()
		for mk, m := range fresh {
			w.members[mk] = m
		}
		for i, j := range jobs {
			if j.named {
				r := named[i]
				if r.err != nil {
					w.truncated = true
					continue
				}
				w.truncated = w.truncated || r.truncated
				w.dropped += r.dropped
				level = append(level, w.fromTableUses(j.table, r.sites)...)
				continue
			}
			m := w.members[memberKey{j.hit.slot, j.hit.table}]
			w.unsure[j.hit.slot] = m.unsure
			if len(m.sites) == 0 && m.unsure == 0 {
				if n := w.notes[j.hit.table+"@"+j.hit.file]; n != nil && !hasString(n.NoCalls, j.hit.slot.Struct+"."+j.hit.slot.Member) {
					n.NoCalls = append(n.NoCalls, j.hit.slot.Struct+"."+j.hit.slot.Member)
				}
			}
			// メンバーの検索は表を問わないので、受け手が別の表そのものなら外してある
			// （memberCallSites）。表の名前を via にして、どのメンバーかを How に書く
			for _, g := range w.fromSites(j.hit.table, m.sites, true) {
				g.How = "calls ->" + j.hit.slot.Member + " of"
				level = append(level, g)
			}
		}
	}
	return level
}

// noSuchName は、word が索引に無い（定義も参照も無い）とき、そう言う文と近い名前を返す。
// --type の struct が分かれば、その struct のメンバーから近い名前を探す。索引が無い・
// 引けないときは決められないので ok = false（ふつうに探す）。
func (e *Engine) noSuchName(ctx context.Context, word, typ string, res *ImpactResult) (string, bool) {
	refs, ok := search.GtagsRawRefLines(ctx, word, e.Root)
	if !ok || len(refs) > 0 {
		return "", false
	}
	if typ != "" {
		if owner, members, found := search.StructMembers(e.Root, typ); found {
			res.Struct = owner
			var names []string
			for _, m := range members {
				names = append(names, m.Name)
			}
			msg := "struct " + owner + " has no member " + word + " (and no symbol of that name is in the index), so nothing uses it"
			if c := closeNames(word, names); len(c) > 0 {
				msg += "; close members: " + strings.Join(c, ", ")
			}
			return msg, true
		}
	}
	msg := "no symbol named " + word + " is in the index (no definition and no use), so nothing uses it"
	if c := e.similarSymbols(ctx, word); len(c) > 0 {
		msg += "; close names: " + strings.Join(c, ", ")
	}
	return msg + "; if it was added after the index was built, run `ctrail index --update`", true
}

func sortImpact(fs []ImpactFunc) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].File != fs[j].File {
			return fs[i].File < fs[j].File
		}
		return fs[i].Line < fs[j].Line
	})
}

// topDirs はパスの先頭 n 段のディレクトリ（ルート直下のファイルは "."）。
func topDirs(p string, n int) string {
	parts := strings.Split(strings.ReplaceAll(p, "\\", "/"), "/")
	if len(parts) <= 1 {
		return "."
	}
	parts = parts[:len(parts)-1]
	if len(parts) > n {
		parts = parts[:n]
	}
	return strings.Join(parts, "/") + "/"
}

var (
	useAddrOf = `&\s*\(?\s*`
	useCast   = `(?:\([^()]*\)\s*)?`
)

// useVerb は、呼び出しでない行で name をどう使っているかの言い方を返す（空 = 呼び出し）。
// impact の段で「calls」と書くと、`OSSL_NELEM(ext_defs)`（表の要素数）や
// `s->handshake_func = f`（関数ポインタへの代入）まで呼び出しに見える。
func useVerb(line, name string) string {
	q := `\b` + regexp.QuoteMeta(name) + `\b`
	switch {
	case regexp.MustCompile(q + `\s*\(`).MatchString(line):
		return ""
	case regexp.MustCompile(useAddrOf + q).MatchString(line):
		return "takes the address of"
	case regexp.MustCompile(`(?:^|[^=!<>])=\s*` + useCast + q).MatchString(line):
		return "stores"
	case regexp.MustCompile(`\breturn\s+` + useCast + q).MatchString(line):
		return "returns"
	case regexp.MustCompile(`[(,]\s*` + useCast + q + `\s*[,)]`).MatchString(line):
		return "passes"
	}
	return "uses"
}

// codeLine は file の line 行の、コメントと文字列を落とした行（読めなければ text）。
func (e *Engine) codeLine(file string, line int, text string) string {
	lines, err := search.CachedLines(file)
	if err != nil || line < 1 || line > len(lines) {
		return text
	}
	return search.CodeLines(lines[line-1 : line])[0]
}
