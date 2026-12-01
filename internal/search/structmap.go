package search

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/proc"
)

// 参照マップ。gtags の索引から「どこが、どこの実装を参照しているか」を
// モジュール単位に畳んで返す。
//
// 索引の事実だけを数えるので、1度も読んでいないツリーでも全域が最初から見える。
//
// 数えるのは「参照している (シンボル, 参照元ファイル) の組」で、出現行数では
// ない。同じファイルが同じ関数を10行で呼んでも1と数える。境界の太さとしては
// 行数より安定し、索引のダンプから行番号を復元する必要もなくなる。

// StructEdge は境界をまたぐ参照のひとまとまり。
type StructEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count"` // またいでいる (シンボル, 参照元ファイル) の組数
	// Symbols は見本（多い順・上限 structEdgeSymbolsMax）。エッジの中身へ
	// 飛ぶ足がかりで、全列挙の欄ではない
	Symbols []string `json:"symbols,omitempty"`
	// SymsCapped は見本が打ち切られたこと。シンボル名で絞り込むとき、この行は
	// 見本の範囲でしか判定できない（一致するのに落ちる可能性がある）
	SymsCapped bool `json:"syms_capped,omitempty"`
	// SymbolFiles は Symbols と同じ並びで、各シンボルの定義ファイル（ルート相対）。
	// 行き先がまとまり（statem/）に畳まれているとき、その中のどのファイルかは
	// これでしか分からない。飛んで初めて分かるのでは、図を見ながら読む往復が増える
	SymbolFiles []string `json:"symbol_files,omitempty"`
	// Other はフォーカスの外側（外から の From、外へ の To）を、フォーカスと
	// 枝分かれした直後の段で畳んだ名前。From / To は深さで畳むので、2 段目の
	// モジュールを向くと相手が ssl/ssl_lib.c のようなファイルまで割れる。
	// 「どのモジュールと関係があるか」を読むときはこちらで束ねる
	Other string `json:"other,omitempty"`
}

// StructOmitted は集計から外れたものの数。黙って落とさず、外れた事実を返す。
type StructOmitted struct {
	// SameName は同名の実装が複数あり、どれを指すか索引だけでは決められない
	// ので外したシンボル数。推測で片方に寄せると偽のエッジができる
	SameName int `json:"same_name"`
	// SameNameRefs はそれによって地図に出ていない参照の数。シンボル数だけでは
	// 地図全体のどれくらいが欠けているかが分からない
	SameNameRefs int `json:"same_name_refs"`
	// StaticRefs は static 定義か、.c の中の #define / #undef を名前一致で指して
	// いた他ファイルからの参照。どちらもファイルの外から見えないので、C の規則の
	// 上でありえない結び付き（実測: openssl の apps/vms_term_sock.c にある
	// `# define OPENSSL_SYS_VMS` が、ツリー中から使われる入口に見えていた）
	StaticRefs int `json:"static_refs"`
	// HeaderRefs はヘッダに現れた名前。プロトタイプ宣言が大半で、実装を
	// 使っている側ではないので数えていない
	HeaderRefs int `json:"header_refs"`
	// LocalNames は、ローカル変数と名前が一致しただけとみなして外した名前の数
	// （addr、flags のような短い名前の関数やタグで、使う側の見本に呼び出しやタグの
	// 書き方が 1 つも無いもの）。LocalRefs はそれで外した参照、LocalSample は名前の見本
	LocalNames  int      `json:"local_names,omitempty"`
	LocalRefs   int      `json:"local_refs,omitempty"`
	LocalSample []string `json:"local_sample,omitempty"`
}

// StructOverview は全域を第 depth 階層で畳んだ地図。
type StructOverview struct {
	Edges   []StructEdge  `json:"edges"`
	Omitted StructOmitted `json:"omitted"`
}

// StructFocus は1モジュールの周辺だけを詳細にした眺め。
// 関心の外のモジュール同士のエッジは含めない（描かない、ではなく返さない）。
type StructFocus struct {
	Module   string        `json:"module"`
	Internal []StructEdge  `json:"internal"` // モジュール内のファイル間
	Incoming []StructEdge  `json:"incoming"` // 外 → 中のどのファイルに刺さるか
	Outgoing []StructEdge  `json:"outgoing"` // 中 → 外の何に頼るか
	Omitted  StructOmitted `json:"omitted"`

	// 公開面の狭さ。「モジュールかどうか」は入れ子なので判定できないが、
	// 外からの参照が中の少数に集中しているという事実は測れる。判断は見る側に残す。
	// 小さいまとまりでも公開面が狭ければ「1つの単位」として扱う根拠になる
	// シンボル単位の同じ比はここに無い。表はファイル対まで畳んであり（linux を
	// メモリに載せるため）、複数の参照元をまたぐ「別々のシンボルの数」は
	// 組数の和からは復元できない。出せない数は出さない。
	Files     int `json:"files"`      // 実装ファイル数
	FilesOpen int `json:"files_open"` // うち外から参照されるもの
	// AllFiles はファイル単位で返したときの、配下の実装ファイル全部（深さを問わない）。
	// 参照に現れないファイルも図に並べるために要る
	AllFiles []string `json:"all_files,omitempty"`
}

// structEdgeSymbolsMax は応答の1エッジに添える見本シンボルの数。表は全数を
// 持っている（build 側参照）が、全数を常に送ると linux の全体図で応答が
// 10MB 級になるため、答えに載せる数だけ絞る。残りは structure --from/--to で
// 1エッジずつ引ける。
const structEdgeSymbolsMax = 8

// structTables は dump を1回読んで作る基礎表。集計はこの上で行う。
//
// 参照を1件ずつ持たず、読みながら「ファイル対」に畳む。linux の GRTAGS は
// 850 万件あり、1件ずつ抱えるとメモリが保たない。表示は全て（全域の畳み込みも
// フォーカスも）ファイル対からの再集計で作れるので、粒度はここが下限でよい。
type structTables struct {
	// implFiles は実装(.c 系)に定義があるファイル。シンボル → ファイルの表は
	// 構築中しか要らない（linux では 100 万件になる）ので、畳んだ後は捨てる
	implFiles    []string
	sameName     int
	sameNameRefs int
	staticRefs   int
	headerRefs   int
	// localRefs / localNames は、ローカル変数と名前が一致しただけとして外した参照と名前
	// （structcommon.go）。保存した表には入れず、読んだ後に毎回求める
	localRefs  int
	localNames []string
	edges      map[structPair]*structFileEdge
}

type structPair struct{ src, def string }

type structFileEdge struct {
	count int
	// syms は見本。全数は持たない（エッジ数 × シンボル数はメモリに載らない）。
	// 出現順の先頭数件で、頻度順ではない
	syms []string
}

var structCache struct {
	sync.Mutex
	root    string
	mtime   time.Time // GTAGS の mtime。変わったら作り直す
	exclSeq string    // 除外設定の指紋。設定変更でも作り直す
	tables  *structTables
}

// StructMapOverview は root 全域を畳んだ参照マップを返す。
// depth > 0 なら一律にその階層で畳む。depth == 0 は自動: シェアの大きい塊から
// 重い子を1つずつ取り出して同格に並べる（モジュール境界の深さが揃っていない
// ツリーで、drivers のような巨大な塊の中身が地図に出てくるように）。
func StructMapOverview(ctx context.Context, root string, depth int) (*StructOverview, error) {
	t, err := structTablesFor(ctx, root)
	if err != nil {
		return nil, err
	}
	if depth == 0 {
		return overviewAuto(t), nil
	}
	return overviewFrom(t, depth), nil
}

const (
	// 全体のこの割合を超える塊は、中の重い部分を取り出して同格に並べる。
	// 意味を推測して境界を引くのではなく、重さだけで機械的に割る
	structSplitShare = 0.15
	structMaxGroups  = 40
)

func (t *structTables) omitted() StructOmitted {
	return StructOmitted{
		SameName: t.sameName, SameNameRefs: t.sameNameRefs,
		StaticRefs: t.staticRefs, HeaderRefs: t.headerRefs,
		LocalNames: len(t.localNames), LocalRefs: t.localRefs, LocalSample: t.localNames[:min(len(t.localNames), 8)],
	}
}

func overviewAuto(t *structTables) *StructOverview {
	groups := adaptiveGroups(t, structSplitShare, structMaxGroups)
	lookup := memoGroupLookup(groups)
	agg := map[[2]string]*structEdgeAcc{}
	for p, e := range t.edges {
		from := lookup(p.src)
		to := lookup(p.def)
		if from == to {
			continue
		}
		accumulate(agg, from, to, e, p.def)
	}
	return &StructOverview{Edges: finish(agg), Omitted: t.omitted()}
}

// groupLookup は「最長一致するグループ」を返す関数を作る。
// 親グループと取り出された子グループが同居するので、深い方が勝つ。
func groupLookup(groups map[string]bool) func(string) string {
	return func(rel string) string {
		segs := strings.Split(rel, "/")
		for d := len(segs); d >= 1; d-- {
			p := strings.Join(segs[:d], "/")
			if groups[p] {
				return p
			}
		}
		return structGroup(rel, 1)
	}
}

// memoGroupLookup は同じパスの解決を使い回す版。
func memoGroupLookup(groups map[string]bool) func(string) string {
	base := groupLookup(groups)
	memo := make(map[string]string, 1<<16)
	return func(rel string) string {
		if g, ok := memo[rel]; ok {
			return g
		}
		g := base(rel)
		memo[rel] = g
		return g
	}
}

// fileWeights はファイルごとの重み（そのファイルが端点になっている参照の数）。
// 畳み方の探索はこの表の上で行う。エッジを毎回走査すると linux では
// 66 万件 × 数十回になり、全体図に 26 秒かかっていた（実測）。実ファイルは
// 9 万件程度なので、先にファイル単位へ落としてから探索する。
func fileWeights(t *structTables) map[string]int {
	w := make(map[string]int, 1<<17)
	for p, e := range t.edges {
		w[p.src] += e.count
		w[p.def] += e.count
	}
	return w
}

// adaptiveGroups は第1階層から始め、シェアが share を超えるグループから
// いちばん重い子を1つ取り出す、を上限まで繰り返す。取り出された後の親は
// 「残り」を表すグループとして残る。
func adaptiveGroups(t *structTables, share float64, max int) map[string]bool {
	weights := fileWeights(t)
	groups := map[string]bool{}
	total := 0
	for f, n := range weights {
		groups[structGroup(f, 1)] = true
		total += n
	}
	if total == 0 {
		return groups
	}
	nosplit := map[string]bool{}
	for len(groups) < max {
		lookup := memoGroupLookup(groups)
		w := map[string]int{}
		for f, n := range weights {
			w[lookup(f)] += n
		}
		// しきい値を超える最重のグループ（決定的にするため同重は名前順）
		thr := int(share * float64(total))
		best, bestW := "", 0
		for g, n := range w {
			if nosplit[g] || n <= thr {
				continue
			}
			if n > bestW || (n == bestW && (best == "" || g < best)) {
				best, bestW = g, n
			}
		}
		if best == "" {
			break
		}
		// best の中でいちばん重い子（1段深いまとまり）を取り出す
		d := len(strings.Split(best, "/"))
		cw := map[string]int{}
		for f, n := range weights {
			if lookup(f) != best {
				continue
			}
			if c := structGroup(f, d+1); c != best {
				cw[c] += n
			}
		}
		child, childW := "", -1
		for c, n := range cw {
			if n > childW || (n == childW && c < child) {
				child, childW = c, n
			}
		}
		if child == "" {
			nosplit[best] = true // ファイル単体などこれ以上割れない
			continue
		}
		groups[child] = true
	}
	return groups
}

func overviewFrom(t *structTables, depth int) *StructOverview {
	if depth < 1 {
		depth = 1
	}
	agg := map[[2]string]*structEdgeAcc{}
	for p, e := range t.edges {
		from := structGroup(p.src, depth)
		to := structGroup(p.def, depth)
		if from == to {
			continue
		}
		accumulate(agg, from, to, e, p.def)
	}
	return &StructOverview{Edges: finish(agg), Omitted: t.omitted()}
}

// BriefEdges は上位 top 本を "from>to:件数" に畳む（top<=0 で既定値）。
func BriefEdges(edges []StructEdge, top int) []string {
	if top <= 0 {
		top = structBriefTop
	}
	if len(edges) > top {
		edges = edges[:top]
	}
	out := make([]string, 0, len(edges))
	for _, e := range edges {
		out = append(out, fmt.Sprintf("%s>%s:%d", e.From, e.To, e.Count))
	}
	return out
}

// structBriefTop は既定の本数。openssl 全域で約 1 KB に収まる。
const structBriefTop = 40

// StructMapFocus は module（ディレクトリまたはルート直下のファイル）の
// 周辺だけを返す。外側の相手は module と同じ深さで畳む。
func StructMapFocus(ctx context.Context, root, module string) (*StructFocus, error) {
	t, err := structTablesFor(ctx, root)
	if err != nil {
		return nil, err
	}
	return focusFrom(t, module), nil
}

// StructMapFocusFiles は StructMapFocus のファイル単位版。モジュールの中を 1 段で
// 畳まず、サブディレクトリの中のファイルまで 1 つずつ出す。サブディレクトリを
// またぐ呼び出しの階層を 1 枚で見るためのもので、中が大きいモジュールでは
// 行も線も数百になる（呼び出し側が件数を見て使い分ける）。
func StructMapFocusFiles(ctx context.Context, root, module string) (*StructFocus, error) {
	t, err := structTablesFor(ctx, root)
	if err != nil {
		return nil, err
	}
	return focusFromAt(t, module, true), nil
}

func focusFrom(t *structTables, module string) *StructFocus {
	return focusFromAt(t, module, false)
}

func focusFromAt(t *structTables, module string, fileLevel bool) *StructFocus {
	module = strings.Trim(filepath.ToSlash(module), "/")
	depth := len(strings.Split(module, "/"))
	inMod := func(rel string) bool {
		return rel == module || strings.HasPrefix(rel, module+"/")
	}

	// モジュールの中身は「1段だけ深く」畳む。crypto のような 80 サブディレクトリの
	// モジュールでいきなりファイル粒度まで落とすと、内部エッジが数百本の洪水になる
	// （平坦なモジュールでは depth+1 = ファイルなので、これまでどおりファイルが出る）。
	// もう1段は、そのモジュールを focus にして聞き直す。
	inside := func(rel string) string { return structGroup(rel, depth+1) }
	if fileLevel {
		inside = func(rel string) string { return rel }
	}

	internal := map[[2]string]*structEdgeAcc{}
	incoming := map[[2]string]*structEdgeAcc{}
	outgoing := map[[2]string]*structEdgeAcc{}
	openFiles := map[string]bool{}
	for p, e := range t.edges {
		sin, din := inMod(p.src), inMod(p.def)
		switch {
		case sin && din:
			if a, b := inside(p.src), inside(p.def); a != b {
				accumulate(internal, a, b, e, p.def)
			}
		case din:
			// 入口はモジュール内の「どこに刺さるか」を1段深くまで見せる。
			// 外から刺さる先の偏りが、そのモジュールの公開面をそのまま表す
			accumulate(incoming, structGroup(p.src, depth), inside(p.def), e, p.def)
			openFiles[p.def] = true
		case sin:
			// 出口も「中のどこから出るか」を 1 段深くまで持つ（入口と対称）。
			// まとまり全体で畳むと、あるファイルが外の何を使っているかが引けない
			accumulate(outgoing, inside(p.src), structGroup(p.def, depth), e, p.def)
		}
	}
	files := 0
	for _, f := range t.implFiles {
		if inMod(f) {
			files++
		}
	}
	inc, outg := finish(incoming), finish(outgoing)
	for i := range inc {
		inc[i].Other = siblingGroup(inc[i].From, module)
	}
	for i := range outg {
		outg[i].Other = siblingGroup(outg[i].To, module)
	}
	f := &StructFocus{
		Module:    module,
		Internal:  finish(internal),
		Incoming:  inc,
		Outgoing:  outg,
		Omitted:   t.omitted(),
		Files:     files,
		FilesOpen: len(openFiles),
	}
	if fileLevel {
		for _, p := range t.implFiles {
			if inMod(p) {
				f.AllFiles = append(f.AllFiles, p)
			}
		}
	}
	return f
}

type structEdgeAcc struct {
	count  int
	capped bool // 見本を打ち切った（シンボル名での絞り込みが取りこぼしうる）
	syms   []string
	files  map[string]string // シンボル → 定義ファイル
}

func accumulate(agg map[[2]string]*structEdgeAcc, from, to string, e *structFileEdge, def string) {
	k := [2]string{from, to}
	a := agg[k]
	if a == nil {
		a = &structEdgeAcc{files: map[string]string{}}
		agg[k] = a
	}
	a.count += e.count
	for _, s := range e.syms {
		if slices.Contains(a.syms, s) {
			continue // 重複は上限の判定に入れない（残りが全部重複なら切れていない）
		}
		if len(a.syms) >= structEdgeSymbolsMax {
			a.capped = true
			break
		}
		a.syms = append(a.syms, s)
		a.files[s] = def
	}
}

func finish(agg map[[2]string]*structEdgeAcc) []StructEdge {
	out := make([]StructEdge, 0, len(agg))
	for k, a := range agg {
		// 見本は名前順（頻度は持っていない。全数を保持しないため）
		syms := append([]string(nil), a.syms...)
		sort.Strings(syms)
		files := make([]string, len(syms))
		for i, s := range syms {
			files[i] = a.files[s]
		}
		out = append(out, StructEdge{From: k[0], To: k[1], Count: a.count, Symbols: syms, SymsCapped: a.capped, SymbolFiles: files})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	return out
}

func edgeSymbolsFrom(t *structTables, focus, from, to string) []string {
	pairs := edgeSymbolPairsFrom(t, focus, from, to)
	syms := make([]string, len(pairs))
	for i, p := range pairs {
		syms[i] = p[0]
	}
	return syms
}

// edgeSymbolPairsFrom は (シンボル, 定義ファイル) を名前順で返す。
func edgeSymbolPairsFrom(t *structTables, focus, from, to string) [][2]string {
	return edgeSymbolPairsAt(t, focus, from, to, false)
}

// edgeSymbolPairsAt の fileLevel は、エッジを出した問い合わせがファイル単位
// （StructMapFocusFiles）だったかどうか。畳み方が違うとラベルが一致しない
func edgeSymbolPairsAt(t *structTables, focus, from, to string, fileLevel bool) [][2]string {
	members := edgeMembersAt(t, focus, from, to, fileLevel, 0)
	out := make([][2]string, len(members))
	for i, m := range members {
		out[i] = [2]string{m.Name, m.File}
	}
	return out
}

// StructEdgeSymbol はエッジをまたぐシンボル1つ。Users はそれを使っている
// from 側のファイル（ルート相対、名前順、全部）。「A が B から何を使うか」に
// 答えるとき、使っている側のファイルが分からないと次に開く所が決まらない
type StructEdgeSymbol struct {
	Name  string   `json:"name"`
	File  string   `json:"file"`
	Users []string `json:"users"`
}

// StructEdgeMembers は1エッジの中身と、地図から外れた分の数。
type StructEdgeMembers struct {
	Symbols []StructEdgeSymbol `json:"symbols"`
	Omitted StructOmitted      `json:"omitted"`
}

// StructEdgeSymbolsAt は 1 エッジ (from → to) をまたぐ全シンボルを、定義のファイルと
// 使っている側のファイル付きで返す。depth > 0 は StructMapOverview(depth) と
// 同じ一律の畳み（focus と一緒には使わない。focus の畳み方は focus が決める）。
func StructEdgeSymbolsAt(ctx context.Context, root, focus, from, to string, fileLevel bool, depth int) (*StructEdgeMembers, error) {
	t, err := structTablesFor(ctx, root)
	if err != nil {
		return nil, err
	}
	return &StructEdgeMembers{Symbols: edgeMembersAt(t, focus, from, to, fileLevel, depth), Omitted: t.omitted()}, nil
}

// edgeMembersAt は from → to をまたぐシンボルを名前順で返す。ラベルの畳み方は
// エッジを出した問い合わせに合わせる（focus / fileLevel / depth）。
func edgeMembersAt(t *structTables, focus, from, to string, fileLevel bool, overviewDepth int) []StructEdgeSymbol {
	var member func(src, def string) bool
	switch {
	case focus == "" && overviewDepth > 0:
		// 全体図を一律の深さで畳んだとき（overviewFrom と同じ畳み方）
		member = func(src, def string) bool {
			return structGroup(src, overviewDepth) == from && structGroup(def, overviewDepth) == to
		}
	case focus == "":
		// 全体図と同じ自動畳み。
		lookup := memoGroupLookup(adaptiveGroups(t, structSplitShare, structMaxGroups))
		member = func(src, def string) bool {
			return lookup(src) == from && lookup(def) == to
		}
	default:
		// フォーカスの3面。ラベルの形が面ごとに違う（外は depth 段、中は
		// depth+1 段、外へ の from はモジュール自身）ので、3面の畳み方を
		// 全部当てて、どれかで一致すればそのエッジの一部とみなす。
		// 面をまたいで同じ (from, to) になる組はない: 中のラベルは必ず
		// モジュール接頭辞を持ち、外のラベルは持たない。
		module := strings.Trim(filepath.ToSlash(focus), "/")
		depth := len(strings.Split(module, "/"))
		inMod := func(rel string) bool {
			return rel == module || strings.HasPrefix(rel, module+"/")
		}
		inside := func(rel string) string { return structGroup(rel, depth+1) }
		if fileLevel {
			inside = func(rel string) string { return rel }
		}
		member = func(src, def string) bool {
			sin, din := inMod(src), inMod(def)
			switch {
			case sin && din:
				return inside(src) == from && inside(def) == to
			case din:
				return structGroup(src, depth) == from && inside(def) == to
			case sin:
				return inside(src) == from && structGroup(def, depth) == to
			}
			return false
		}
	}
	type acc struct {
		def   string
		users map[string]bool
	}
	set := map[string]*acc{}
	for p, e := range t.edges {
		if !member(p.src, p.def) {
			continue
		}
		for _, s := range e.syms {
			a := set[s]
			if a == nil {
				a = &acc{def: p.def, users: map[string]bool{}}
				set[s] = a
			} else if p.def < a.def {
				// 表の走査順は決まっていないので、定義ファイルが割れたときは名前の若い方に揃える
				a.def = p.def
			}
			a.users[p.src] = true
		}
	}
	out := make([]StructEdgeSymbol, 0, len(set))
	for s, a := range set {
		users := make([]string, 0, len(a.users))
		for u := range a.users {
			users = append(users, u)
		}
		sort.Strings(users)
		out = append(out, StructEdgeSymbol{Name: s, File: a.def, Users: users})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// siblingGroup は rel を、module と枝分かれした直後の段で畳む
// （module=crypto/bio なら ssl/ssl_lib.c → ssl、crypto/x509/x.c → crypto/x509）。
// 固定の深さで畳むと、浅い相手はファイルまで割れ、深い相手は祖先に溶ける。
// 分かれ目の直下こそが、今いる場所から見た「隣のモジュール」になる。
// 分かれ目にファイルが直接置かれていれば、そのファイルがそのまま出る。
func siblingGroup(rel, module string) string {
	segs := strings.Split(rel, "/")
	msegs := strings.Split(module, "/")
	i := 0
	for i < len(segs)-1 && i < len(msegs) && segs[i] == msegs[i] {
		i++
	}
	return strings.Join(segs[:i+1], "/")
}

func structGroup(rel string, depth int) string {
	segs := strings.Split(rel, "/")
	if len(segs)-1 < depth {
		return rel
	}
	return strings.Join(segs[:depth], "/")
}

// ErrRefMapNotBuilt は表がまだ作られていないことを表す。
// 呼び出し側はこれを見て「生成しますか」を出す（勝手に数十秒使わない）。
var ErrRefMapNotBuilt = errors.New("reference map not built")

// RefMapStatus は参照マップの状態。status と structure が「作るには --build」と言う材料。
type RefMapStatus struct {
	Indexed bool  `json:"indexed"`  // gtags 索引があるか
	Built   bool  `json:"built"`    // 使える表があるか
	Stale   bool  `json:"stale"`    // 表はあるが索引が更新されている
	IndexMB int64 `json:"index_mb"` // 索引 (GTAGS + GRTAGS) の大きさ
}

// RefMapStat は参照マップの状態を返す。
func RefMapStat(root string) RefMapStatus {
	st := RefMapStatus{}
	fi, err := os.Stat(filepath.Join(root, "GTAGS"))
	if err != nil {
		return st
	}
	st.Indexed = true
	var total int64 = fi.Size()
	if rfi, err := os.Stat(filepath.Join(root, "GRTAGS")); err == nil {
		total += rfi.Size()
	}
	st.IndexMB = (total + 1<<20 - 1) >> 20 // 切り上げ: 索引があれば 1 以上
	// 生成にかかる秒数は出さない。かかる時間のほとんどは gtags --dump で、
	// 索引の大きさとは比例しない（実測: pg 26MB で 17 秒、linux の一部 90MB で
	// 47 秒、linux 全体 1511MB で 67 秒）。「約 2 秒」と出して 17 秒待たせるより、
	// 索引の大きさだけを伝える
	if _, ok := loadRefMapCache(root, fi.ModTime(), fi.Size(), excludeFingerprint(root)); ok {
		st.Built = true
		return st
	}
	// ヘッダが合わないだけで表そのものはある = 索引が更新された
	if _, err := os.Stat(refMapCachePath(root)); err == nil {
		st.Stale = true
	}
	return st
}

func excludeFingerprint(root string) string { return strings.Join(ExcludesFor(root), "\n") }

// structTablesFor は基礎表を返す。無ければ作らずに ErrRefMapNotBuilt を返す。
// 索引のダンプは linux で 67 秒かかるので、要求されていない生成は始めない。
func structTablesFor(ctx context.Context, root string) (*structTables, error) {
	return refMapTables(ctx, root, false)
}

// BuildRefMap は基礎表を作って保存する。progress には進捗の行が渡る。
func BuildRefMap(ctx context.Context, root string, progress func(string)) error {
	if progress != nil {
		refMapProgress.Store(&progress)
		defer refMapProgress.Store(nil)
	}
	_, err := refMapTables(ctx, root, true)
	return err
}

// refMapProgress は構築中の進捗の宛先。構築は同時に1つだけ（ロックで直列化）。
var refMapProgress atomic.Pointer[func(string)]

func refMapNote(format string, args ...any) {
	if fn := refMapProgress.Load(); fn != nil {
		(*fn)(fmt.Sprintf(format, args...))
	}
}

func refMapTables(ctx context.Context, root string, build bool) (*structTables, error) {
	fi, err := os.Stat(filepath.Join(root, "GTAGS"))
	if err != nil {
		return nil, fmt.Errorf("gtags index required: GTAGS not found under %s", root)
	}
	fp := excludeFingerprint(root)

	structCache.Lock()
	defer structCache.Unlock()
	if structCache.root == root && structCache.mtime.Equal(fi.ModTime()) &&
		structCache.exclSeq == fp && structCache.tables != nil {
		return structCache.tables, nil
	}
	t, ok := loadRefMapCache(root, fi.ModTime(), fi.Size(), fp)
	if !ok {
		if !build {
			return nil, ErrRefMapNotBuilt
		}
		if t, err = buildStructTables(ctx, root); err != nil {
			return nil, err
		}
		refMapNote("saving...")
		saveRefMapCache(root, fi.ModTime(), fi.Size(), fp, t)
		refMapNote("done: %d files, %d file-to-file links", len(t.implFiles), len(t.edges))
	}
	t.dropLocalNames(root)
	structCache.root, structCache.mtime, structCache.exclSeq, structCache.tables = root, fi.ModTime(), fp, t
	return t, nil
}

var reStructEntry = regexp.MustCompile(`^\s*(\S+)\t\s*(\d+)\s`)

func buildStructTables(ctx context.Context, root string) (*structTables, error) {
	// GPATH: ファイル番号 → root 相対パス
	refMapNote("reading the file list (GPATH)...")
	id2path := map[string]string{}
	err := gtagsDump(ctx, root, "GPATH", func(l string) {
		p := strings.Split(l, "	")
		// データ行は `./path<TAB>番号`。メタ行（先頭スペース + __.）と
		// 逆引き行（`番号<TAB>./path`）はここで落ちる
		if len(p) < 2 || !strings.HasPrefix(p[0], "./") {
			return
		}
		id := strings.TrimSpace(p[1])
		if id == "" || strings.IndexFunc(id, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return
		}
		rel := strings.TrimPrefix(strings.TrimSpace(p[0]), "./")
		// GPATH も信用できない入力。ツリーの外・UNC・../ で抜ける欄は使わない
		if _, ok := tagsFilePath(root, rel); !ok {
			return
		}
		if IsExcluded(filepath.Join(root, filepath.FromSlash(rel))) {
			return // 除外したファイルは定義側にも参照側にも出さない
		}
		id2path[id] = rel
	})
	if err != nil {
		return nil, err
	}

	// GTAGS: 定義。実装(.c 系)にある1定義のシンボルだけを使う。
	// ヘッダの宣言やマクロまで定義に数えると「全員が公開ヘッダを見ている」
	// という当たり前がエッジを埋める（実測: 上位が全部 include 行きになった）
	refMapNote("reading definitions (GTAGS)... %d files", len(id2path))
	t := &structTables{edges: map[structPair]*structFileEdge{}}
	defFile := map[string]string{}
	// 「見えている定義がすべて static」なシンボル。1つでも外から見える定義が
	// あれば false に落とす（先に見えたほうで決めると、読む順で結果が変わる）。
	// すべて static なら、定義していないファイルからの参照は C の規則の上で
	// ありえないので落とす（structDefKind 参照）。
	allStatic := map[string]bool{}
	dict := map[byte]string{}
	dup := map[string]bool{}
	// 同名の実装が複数あるシンボルの、定義ファイル一覧。参照元が自分でも
	// 定義しているなら、その参照はその定義を指す（C の規則。static は
	// ファイルの外から見えない）。推測ではないので使ってよい
	multi := map[string][]string{}
	err = gtagsDump(ctx, root, "GTAGS", func(l string) {
		if strings.HasPrefix(l, " __.COMPRESS") {
			dict = structCompress(l)
			return
		}
		sym, id, image, ok := structEntry(l)
		if !ok {
			return
		}
		f := id2path[id]
		if f == "" || !isImplFile(f) {
			return
		}
		isStatic, _ := structDefKind(image, dict)
		// .c の中の #define / #undef は static と同じ扱い: 他の翻訳単位は .c を
		// include しないので、その名前は外から見えない。ヘッダに同名のマクロが
		// あれば他所が指すのはそちら。無ければ（SDK のマクロなど）ツリー外
		if structDefIsMacro(image, dict) {
			isStatic = true
		}
		if v, seen := allStatic[sym]; !seen {
			allStatic[sym] = isStatic
		} else if v && !isStatic {
			allStatic[sym] = false
		}
		if prev, seen := defFile[sym]; seen {
			if prev != f {
				if !dup[sym] {
					dup[sym] = true
					t.sameName++
					multi[sym] = []string{prev}
				}
				multi[sym] = append(multi[sym], f)
			}
			return
		}
		defFile[sym] = f
	})
	if err != nil {
		return nil, err
	}
	for sym := range dup {
		delete(defFile, sym)
	}
	impl := map[string]bool{}
	for _, f := range defFile {
		impl[f] = true
	}
	for f := range impl {
		t.implFiles = append(t.implFiles, f)
	}
	sort.Strings(t.implFiles)

	refMapNote("reading references (GRTAGS)... %d source files with definitions", len(t.implFiles))
	// GRTAGS: 参照。読みながらファイル対へ畳む（1件ずつは保持しない）
	err = gtagsDump(ctx, root, "GRTAGS", func(l string) {
		sym, id, _, ok := structEntry(l)
		if !ok {
			return
		}
		src := id2path[id]
		if src == "" || !isSourceFile(src) {
			return
		}
		if !isImplFile(src) {
			// ヘッダに出てくる名前はプロトタイプ宣言が大半で、実装を使って
			// いるわけではない（実測: openssl でヘッダ発のエッジ 1105 本は
			// すべて、実装からの参照が1本も無い＝宣言だけで生まれた線）。
			// マクロ本体からの本物の呼び出しも混ざるが、それを使っているのは
			// マクロを展開した側であって、宣言しているヘッダではない。
			t.headerRefs++
			return
		}
		if allStatic[sym] && defFile[sym] != src && !slices.Contains(multi[sym], src) {
			// static はファイルの外から見えない。名前が一致しただけの他人。
			// 同名が複数あっても、全部 static なら同じことが言える。
			t.staticRefs++
			return
		}
		def := defFile[sym]
		if def == "" {
			fs := multi[sym]
			if fs == nil {
				return // ツリー外の定義（libc 等）。同名の問題ではない
			}
			if !slices.Contains(fs, src) {
				t.sameNameRefs++ // どの実装を指すか決められない参照
				return
			}
			def = src // 同じファイルの定義を指す
		}
		if src == def {
			// 自分自身への参照は、どの畳み方でも境界をまたがない。
			// 表に持つとエッジ数と保存が無駄に膨らむ
			return
		}
		k := structPair{src: src, def: def}
		e := t.edges[k]
		if e == nil {
			e = &structFileEdge{}
			t.edges[k] = e
		}
		e.count++
		// 全シンボルを持つ。かつては見本 8 件で打ち切っていたが、実測すると
		// 全数でも openssl +0.0MB / linux +0.7MB (72.7万シンボル、最大 234/エッジ)
		// で、上限が守っていたものはほぼ無かった。GRTAGS は (シンボル, ファイル)
		// ごとに1レコードなので、1つのファイル対に同じ名前は二度来ない。
		e.syms = append(e.syms, sym)
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// GTAGS の定義レコードは `シンボル<TAB>ファイル番号 @n 行番号 定義行のソース`
// という形で、定義行そのものが入っている。@n は定義中のシンボル名、@x は
// 圧縮辞書 (メタレコード __.COMPRESS) の語。ここを読めば、追加の入出力なしに
// 「static か」「関数か」が分かる。
var reStructDefImage = regexp.MustCompile(`^@n\s+\d+\s+(.*)$`)

// structCompress は __.COMPRESS メタレコードの辞書 (文字 → 語)。
// 実測した gtags 6 では define / typedef の2語だけだが、辞書は DB が持っている
// ものなので読んで使う。読まずに前方一致で "static" を見ると、辞書に static が
// 入った DB では判定が黙って 0 件になる。
func structCompress(line string) map[byte]string {
	fs := strings.Fields(line)
	dict := map[byte]string{}
	for _, f := range fs {
		if len(f) > 1 && !strings.HasPrefix(f, "__.") {
			dict[f[0]] = f[1:]
		}
	}
	return dict
}

func expandImage(img string, dict map[byte]string) string {
	if !strings.Contains(img, "@") {
		return img
	}
	var b strings.Builder
	for i := 0; i < len(img); i++ {
		if img[i] != '@' || i+1 >= len(img) {
			b.WriteByte(img[i])
			continue
		}
		c := img[i+1]
		if w, ok := dict[c]; ok {
			b.WriteString(w)
			i++
			continue
		}
		b.WriteByte(img[i])
	}
	return b.String()
}

// structDefKind は定義行のソースから、ファイル外から参照されうるか (static で
// ないか) と、関数かどうかを見る。
//
// static はそのファイルの外から参照できない (C のリンケージ規則)。にもかかわらず
// 他ファイルからの参照が名前一致で結び付くのは、gtags が名前だけで突き合わせて
// いるため — 他のファイルのローカル変数 `cnt` が `static int cnt;` への参照に
// 化ける。規則の上でありえない結び付きなので、推測ではなく落としてよい。
//
// 型と名前が別の行に書かれた定義 (static が前の行にある) は取りこぼす。
// 取りこぼしても偽のエッジが残るだけで、本物のエッジは消えない。
func structDefKind(image string, dict map[byte]string) (isStatic, isFunc bool) {
	m := reStructDefImage.FindStringSubmatch(image)
	if m == nil {
		return false, false
	}
	src := strings.TrimSpace(expandImage(m[1], dict))
	isStatic = strings.HasPrefix(src, "static ") || strings.HasPrefix(src, "static\t")
	// 定義行のシンボル直後が '(' なら関数。@n は定義中のシンボル名を指す。
	isFunc = strings.Contains(strings.ReplaceAll(src, " ", ""), "@n(")
	return isStatic, isFunc
}

// structDefIsMacro は定義行が #define / #undef かを返す（`# define X` の字下げ付きも含む）。
func structDefIsMacro(image string, dict map[byte]string) bool {
	m := reStructDefImage.FindStringSubmatch(image)
	if m == nil {
		return false
	}
	return reStructDefine.MatchString(expandImage(m[1], dict))
}

var reStructDefine = regexp.MustCompile(`^\s*#\s*(define|undef)\b`)

// structEntry は1レコードを シンボル / ファイル番号 / 残り (行番号と、GTAGS なら
// 定義行のソース) に割る。
func structEntry(line string) (sym, id, image string, ok bool) {
	if strings.HasPrefix(line, " __.") {
		return "", "", "", false // メタレコード
	}
	m := reStructEntry.FindStringSubmatchIndex(line)
	if m == nil {
		return "", "", "", false
	}
	// m[1] は正規表現全体の終端。その先が行番号と（GTAGS なら）定義行のソース。
	return line[m[2]:m[3]], line[m[4]:m[5]], strings.TrimLeft(line[m[1]:], " \t"), true
}

func isImplFile(rel string) bool {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".c", ".cc", ".cpp", ".cxx":
		return true
	}
	return false
}

func isSourceFile(rel string) bool {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx":
		return true
	}
	return false
}

// gtagsDump は gtags --dump <db> の出力を1行ずつ fn へ渡す。
//
// 出力を丸ごと受け取ってはいけない: linux の GRTAGS / GTAGS は 591MB / 920MB あり、
// 文字列として抱えるとメモリが保たない。パイプを流しながら畳む。
//
// ダンプ形式は gtags の内部表現で、公式に文書化された API ではない。形式が
// 変わって読めなくなったときに黙って空の地図を返さないよう、1行も無かった
// 場合はエラーにする（呼び出し側でテストが検出する）。
func gtagsDump(ctx context.Context, root, db string, fn func(string)) error {
	bin := resolveGtagsBin()
	cmd := proc.CommandContext(ctx, bin, "--dump", db)
	cmd.Dir = root
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("gtags --dump %s failed: %v", db, err)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 256*1024), 8*1024*1024) // 参照の多い語は1行が長い
	n := 0
	for sc.Scan() {
		n++
		fn(sc.Text())
	}
	scanErr := sc.Err()
	// 読むのをやめた（長すぎる行）ときも gtags がパイプへの書き込みで詰まらないよう読み捨てる
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	// 取り消しで kill した終了は「gtags が失敗した」ではなく取り消しとして返す
	if err := ctx.Err(); err != nil {
		return err
	}
	if waitErr != nil && scanErr == nil {
		return fmt.Errorf("gtags --dump %s failed: %v", db, waitErr)
	}
	if scanErr != nil {
		return fmt.Errorf("gtags --dump %s: %v", db, scanErr)
	}
	if n < 2 {
		return fmt.Errorf("gtags --dump %s returned no records", db)
	}
	return nil
}
