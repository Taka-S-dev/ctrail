package engine

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- callers ----

// CallerNode は呼び出し元の1件。Callers は更に上の呼び出し元（depth > 1 のとき）。
type CallerNode struct {
	Func     string `json:"func"` // 空 = ファイルスコープの登録（関数ポインタの表など）
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"` // 呼び出し元の関数の定義行
	CallLine int    `json:"call_line"`
	Indirect bool   `json:"indirect,omitempty"`
	// Table は Func が関数ではなく、関数ポインタの表（ファイルスコープの初期化子）の
	// 変数名であること。表の名前を使っている所を辿るので、表を通した呼び出しも
	// 1 段先まで見える。表は呼ばれる物ではないので、使う所が無くても入口ではない
	Table bool `json:"table,omitempty"`
	// Reaches は、同じ名前の定義が複数あって、どれの話か指されていないとき、
	// この呼び出しが届く定義のファイル（static はそのファイルの中からしか呼べない）。
	// 末尾の ? は、外部リンケージの定義が複数あって近さで選んだだけ（リンクの仕方で決まる）
	Reaches string `json:"reaches,omitempty"`
	// Slot は、Table のとき、関数が入っている構造体の型とメンバー
	Slot *Slot `json:"slot,omitempty"`
	// Param は、関数を引数として受け取り、その引数を呼んでいる行であること（コールバック）。
	// 何番目の引数か（1 始まり）
	Param int `json:"param,omitempty"`
	// Relay は Param のとき、受け取った関数を呼ばずに渡し直して、この行へ届けた関数
	// （外側から > でつなぐ）。直接受け取って呼んでいるなら空
	Relay string `json:"relay,omitempty"`
	// Arg は --arg N のときの、この呼び出しが N 番目の引数に渡している式
	Arg string `json:"arg,omitempty"`
	// ArgValue は Arg をマクロの値まで計算した数（式そのものが数なら空）
	ArgValue string `json:"arg_value,omitempty"`
	// ViaMacro は、関数を本体で呼んでいるマクロを呼んでいる行であること。そのマクロの名前
	ViaMacro string `json:"via_macro,omitempty"`
	// Pasted は、名前がどこにも書かれておらず、この行のマクロの呼び出しが ## で名前を
	// 作っていること（`DEF_SCSI_QCMD(f)` の展開が `f##_lck(cmd)` を呼ぶ）。そのマクロの名前。
	// 呼び出しか定義かは展開を読むまで分からないので、上へは辿らない
	Pasted string `json:"pasted,omitempty"`
	// Through は、表のメンバーを通して呼んでいる行（`o->read(...)`）であること。そのメンバー名
	Through string `json:"through,omitempty"`
	// Grammar は、Func が関数ではなく yacc / lex の規則のアクションであること（Func は規則の
	// 名前、lex ならパターン）。呼ぶのは生成されたパーサーなので、上へは辿らない
	Grammar bool `json:"grammar,omitempty"`
	// Define は、関数の外の行が #define の本体の中で、そのマクロの名前（登録ではない）
	Define string `json:"define,omitempty"`
	// Teardown は、関数（か、それを持つ表）を外す関数（unregister_filesystem など）に渡している
	// 行であること。その関数の名前。呼び出しにつながらないので、上へは辿らない
	Teardown string `json:"teardown,omitempty"`
	Cond     *Cond  `json:"cond,omitempty"` // 呼び出しの行を囲む #if
	// When は呼び出しの行が実行される条件（外側から: if / else / case / 前の早い return）
	When []string `json:"when,omitempty"`
	// Held は --held のときの、呼び出しの行で持っているロック（locks.go。末尾の ? は一部の道でだけ）
	Held []string `json:"held,omitempty"`
	// HeldOuter は --held のときの、呼び出し元の関数を呼んでいる側（上の段）が持っている
	// ロック（「ロック (by 関数)」。一部の呼び出し元だけなら ?）。上の段を辿ったときだけ
	HeldOuter []string `json:"held_outer,omitempty"`
	Text      string   `json:"text,omitempty"` // 呼び出し行のソース
	// WrittenBy は、呼び出し元の関数が関数形のマクロで書かれていること（`SYSCALL_DEFINE3(read,
	// ...) {`）。Func はマクロの名前で、これはマクロの最初の引数。その関数は名前を貼り合わせて
	// 作られるので、上の呼び出し元は名前では探せない
	WrittenBy string       `json:"written_by,omitempty"`
	Stop      string       `json:"stop,omitempty"` // 上へ辿るのを止めた理由
	Callers   []CallerNode `json:"callers,omitempty"`
	// MoreCalls は同じ関数の中の 2 つ目からの呼び出し（行は関数ごとに 1 つにまとめるが、
	// 呼び出しの行は落とさない）
	MoreCalls []MoreCall `json:"more_calls,omitempty"`
	// tableUse は、表を名前で使っているだけ（関数の入っているメンバーを呼ばない）こと。上へは辿らない
	tableUse bool
}

// MoreCall は呼び出し元の関数の中の、もう 1 つの呼び出しの行。
type MoreCall struct {
	CallLine int      `json:"call_line"`
	Text     string   `json:"text,omitempty"`
	Arg      string   `json:"arg,omitempty"`
	ArgValue string   `json:"arg_value,omitempty"`
	When     []string `json:"when,omitempty"`
	Held     []string `json:"held,omitempty"`
}

// moreCalls は search がまとめたほかの呼び出しの行に、その行のソースを付ける。
func moreCalls(s search.CallSite) []MoreCall {
	if len(s.More) == 0 {
		return nil
	}
	lines, _ := search.CachedLines(s.File)
	out := make([]MoreCall, 0, len(s.More))
	for _, l := range s.More {
		m := MoreCall{CallLine: l}
		if l >= 1 && l <= len(lines) {
			m.Text = strings.TrimSpace(lines[l-1])
		}
		out = append(out, m)
	}
	return out
}

type CallersResult struct {
	Word      string       `json:"word"`
	Depth     int          `json:"depth"`
	Callers   []CallerNode `json:"callers"`
	Engine    string       `json:"engine,omitempty"`
	Truncated bool         `json:"truncated,omitempty"`
	// Cap は、直接の呼び出し元の一覧を切ったときの上限（関数の数。パスの順の先頭から取った）
	Cap int `json:"cap,omitempty"`
	// Dropped は名前は合うが、別のファイルにある同名の定義（static）に届く呼び出しとして外した数
	Dropped int `json:"dropped,omitempty"`
	// CompiledOut はビルドの設定で切れているとして落とした行の数（only-built）
	CompiledOut int `json:"compiled_out,omitempty"`
	// Unsure は、表のメンバーを呼んでいる所のうち、受け手の型を辿れずに数えなかった数
	Unsure int `json:"unsure,omitempty"`
	// Arg は --arg で見た引数の番号、Args は渡している式ごとの数（多い順）
	Arg  int        `json:"arg,omitempty"`
	Args []ArgCount `json:"args,omitempty"`
	// Value は --value で絞った値、Matched は合った呼び出しの数、ValueUnread は引数が
	// 読めずに外した呼び出しの数
	Value       string `json:"value,omitempty"`
	Matched     int    `json:"matched,omitempty"`
	ValueUnread int    `json:"value_unread,omitempty"`
	// Fanout は、上へ辿る関数の数の上限に達して、残りを辿らなかったこと
	Fanout bool `json:"fanout,omitempty"`
	// MacroCut は、ラッパーマクロの呼び出し元を時間の上限で調べきれなかったこと
	MacroCut bool `json:"macro_cut,omitempty"`
	// TableUsers は、表を入れた表（入れ子の表）を名前で使っているが、関数の入っている
	// メンバーを呼んでいない関数として外した数（添字で引く、大きさを比べるだけの所）
	TableUsers int `json:"table_users,omitempty"`
	// TableOther は、表を名前で使っているが、関数の入っているメンバーとは別のメンバーしか
	// 通さない関数として外した数（`smgrsw[i].smgr_open(...)` は smgr_readv の mdreadv に
	// 届かない）。impact の数え方と同じ。TableOtherIn はその表の名前
	TableOther   int      `json:"table_other,omitempty"`
	TableOtherIn []string `json:"table_other_in,omitempty"`
	// Held は --held で各行に持っているロックを付けたこと。Locked は、聞かれた名前が
	// _locked で終わる（呼ぶ側がロックを持っている決まり）こと
	Held   bool `json:"held,omitempty"`
	Locked bool `json:"locked,omitempty"`
	// Asserts は --held のときの、聞かれた関数が持っていると言い切るロック
	// （lockdep_assert_held(&l)、Assert(LWLockHeldByMe(l))、__must_hold(&l)。「ロック@行」）
	Asserts []string `json:"asserts,omitempty"`
	// Unknown は、聞かれた名前が索引のどこにも定義されていないこと（「呼び出し元が無い」とは別）
	Unknown bool `json:"unknown,omitempty"`
	// Exported は、聞かれた名前を書き出している関数の外の行（`EXPORT_SYMBOL_GPL(f);`）。
	// 呼び出しでも関数ポインタへの登録でもないので、呼び出し元には並べずここに書く
	Exported []ExportMark `json:"exported,omitempty"`
	Hint     string       `json:"hint,omitempty"`
}

// ExportMark は名前を書き出しているマクロの行。
type ExportMark struct {
	Macro string `json:"macro"`
	File  string `json:"file"`
	Line  int    `json:"line"`
}

// callersExpandMax と callersTimeBudget は、深さ 2 以上で上へ辿る関数の数と時間の上限。
const (
	callersExpandMax  = 150
	callersTimeBudget = 20 * time.Second
)

// macroCallersBelow より直接の呼び出し元が少ないときだけ、ラッパーマクロ越しの呼び出しを探す。
const macroCallersBelow = 50

// returnsTable は text が表 table（のアドレス）をそのまま返す行か（`return &t;`、
// `PG_RETURN_POINTER(&t);` のような返すマクロ）。`return register(&t);` は返す値が別。
func returnsTable(text, table string) bool {
	t := regexp.QuoteMeta(table)
	re := `^\s*(?:return\s*(?:\(\s*)?&?\s*` + t + `\s*(?:\)\s*)?;|[A-Z][A-Z0-9_]*RETURN[A-Z0-9_]*\s*\(\s*&?\s*` + t + `\s*\))`
	return regexp.MustCompile(re).MatchString(strings.TrimSpace(text))
}

// callerSites は1段ぶんの呼び出し元。名前を書き出すだけの行（EXPORT_SYMBOL）は外す。
func (e *Engine) callerSites(ctx context.Context, word, dir, glob string) ([]search.CallSite, string, bool, error) {
	sites, engine, truncated, err := e.callerSitesRaw(ctx, word, dir, glob, callerSitesCap)
	sites, _ = splitExports(sites, word)
	return sites, engine, truncated, err
}

// reExportMacro は名前を書き出すマクロの名前（EXPORT_SYMBOL、EXPORT_SYMBOL_GPL、
// EXPORT_SYMBOL_NS_GPL、EXPORT_IPV6_MOD、__EXPORT_SYMBOL など、EXPORT の語を含むもの）。
var reExportMacro = regexp.MustCompile(`^(?:[A-Za-z0-9_]*_)?EXPORT(?:_[A-Za-z0-9_]*)?$`)

// reExportLine は関数の外の `MACRO(name[, ...]);` の行。
var reExportLine = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\(\s*([A-Za-z_]\w*)\s*(?:,[^()]*)?\)\s*;?\s*$`)

// splitExports は、関数の外で word を書き出しているだけの行（`EXPORT_SYMBOL(word);`）を
// 呼び出し元から外し、別に返す。書き出しは呼び出しでも関数ポインタへの登録でもない
// （登録として数えると、関数ポインタを通る呼び出しを見落としたかのような注意が出る）。
func splitExports(sites []search.CallSite, word string) ([]search.CallSite, []search.CallSite) {
	var exp []search.CallSite
	kept := sites[:0:0]
	other := false
	for _, s := range sites {
		if s.Func == "" && exportsOther(s.Text, word) {
			// 同じ名前から作る別の記号の書き出し（トレースポイント）。関数の使用ではない
			other = true
			continue
		}
		if s.Func == "" && exportMacro(s.Text, word) != "" {
			exp = append(exp, s)
			continue
		}
		kept = append(kept, s)
	}
	if len(exp) == 0 && !other {
		return sites, nil
	}
	return kept, exp
}

// reDerivedExport は、引数の名前から作る別の記号を書き出すマクロ
// （EXPORT_TRACEPOINT_SYMBOL(kmalloc) は __tracepoint_kmalloc、EXPORT_STATIC_CALL(f) は
// 呼び出しの鍵を書き出す。kmalloc や f そのものではない）。
var reDerivedExport = regexp.MustCompile(`TRACEPOINT|STATIC_CALL`)

// exportsOther は text が word から作る別の記号を書き出す行か。
func exportsOther(text, word string) bool {
	m := reExportLine.FindStringSubmatch(strings.TrimSpace(text))
	return m != nil && m[2] == word && reExportMacro.MatchString(m[1]) && reDerivedExport.MatchString(m[1])
}

// exportMacro は text が word を書き出すマクロの呼び出しなら、そのマクロの名前を返す。
func exportMacro(text, word string) string {
	m := reExportLine.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil || m[2] != word || !reExportMacro.MatchString(m[1]) || reDerivedExport.MatchString(m[1]) {
		return ""
	}
	return m[1]
}

// callerSitesCap は 1 段ぶんの呼び出し元の一覧の上限（関数の数）。索引の順（パスの順）の
// 先頭から取るので、超えたときの一覧は前の方のディレクトリに偏った抜き出しになる。
// callerSitesAllCap は数えるため（--group）に全部を読むときの上限。
var (
	callerSitesCap    = 1000
	callerSitesAllCap = 20000
)

// callerSitesRaw は callerSites の、書き出しの行を外す前。limit は関数の数の上限。
func (e *Engine) callerSitesRaw(ctx context.Context, word, dir, glob string, limit int) ([]search.CallSite, string, bool, error) {
	scope, err := e.Dir(dir)
	if err != nil {
		return nil, "", false, err
	}
	sites, engine, truncated, err := search.FindRefSites(ctx, search.RefQuery{
		Word:        word,
		Root:        e.Root,
		Scope:       scope,
		Glob:        glob,
		CallersOnly: true,
		// これで全部かを見る一覧なので上限は高く取り、触れたら truncated で伝える
		Limit: limit,
	})
	if err != nil {
		return sites, engine, truncated, err
	}
	// 表の中で取り込む並びのヘッダーの行は、その表の要素（xmacro.go）
	return e.xmacroSites(ctx, word, sites), engine, truncated, nil
}

// callerSitesOf は defFile にある name の定義に届く呼び出し元だけを返す（visibility.go）。
// defFile が空で定義が複数なら絞らない。第5戻り値は、別の定義に届くとして外した数。
func (e *Engine) callerSitesOf(ctx context.Context, name, defFile, dir, glob string) ([]search.CallSite, string, bool, int, error) {
	sites, engine, truncated, err := e.callerSites(ctx, name, dir, glob)
	if err != nil {
		return nil, engine, truncated, 0, err
	}
	sites = dropNameCollisions(dropShadowed(sites, name), name)
	sites, dropped := e.visibleSites(ctx, name, defFile, sites)
	// static の表や変数は、同じ名前が別のファイルにあっても、使えるのは自分のファイルの中だけ
	if defFile != "" && e.isPtrVar(ctx, name) {
		if own := e.staticVarFile(ctx, name, e.Abs(defFile)); own != "" {
			kept := sites[:0:0]
			for _, s := range sites {
				if exactFile(s.File, own) {
					kept = append(kept, s)
				}
			}
			dropped += len(sites) - len(kept)
			sites = kept
		}
	}
	return e.dropCompiledOut(ctx, sites), engine, truncated, dropped, nil
}

// dropShadowed は、その関数の中で name が引数かローカル変数になっている所を外す。
// C ではその変数が同名の関数を隠すので、そこでの name は関数のことではない。
func dropShadowed(sites []search.CallSite, name string) []search.CallSite {
	type fileScopes struct {
		lines []string
		frs   []search.FuncRange
	}
	files := map[string]*fileScopes{}
	m := newLocalMatcher(name)
	out := sites[:0:0]
	for _, s := range sites {
		if s.Func == "" || s.Table {
			out = append(out, s)
			continue
		}
		fs, ok := files[s.File]
		if !ok {
			fs = &fileScopes{}
			if lines, err := search.CachedLines(s.File); err == nil {
				fs.lines, fs.frs = lines, search.CachedFunctionRanges(s.File)
			}
			files[s.File] = fs
		}
		sc := funcScope{lines: fs.lines}
		for _, fr := range fs.frs {
			if fr.Start <= s.CallLine && s.CallLine <= fr.End {
				sc.start, sc.end = fr.Start, fr.End
			}
		}
		if m.in(sc) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// Callers は word を呼んでいる所を上へ辿る。depth は 1〜5。循環は止める。
// コメント・文字列の中だけの出現と #if 0 の中は除く。関数ポインタ経由や
// マクロが作る呼び出しは見えないので、直接の呼び出しについての答えになる。
// word は `name@file` で、同じ名前のうちそのファイルの定義を指せる。上の段は、
// 呼び出し元の関数が定義されているファイルで同じように絞る。
// CallersOptions は呼び出し元の問いの指定。
type CallersOptions struct {
	Word  string
	Dir   string
	Glob  string
	Depth int
	Arg   int // 1 以上なら、呼び出しごとにその番目の引数を読む
	// Value は Arg と一緒に使い、その引数がこれに合う呼び出しだけを残す（文字の一致か正規表現。
	// マクロの値が分かれば値でも比べる: GIN_EXCLUSIVE は BUFFER_LOCK_EXCLUSIVE に合う）
	Value string
	// Held は、呼び出しの行ごとに、そこで持っているロックを付けること
	Held bool
	// All は、直接の呼び出し元を上限（callerSitesCap）で切らずに全部読むこと。所ごとに数える
	// （--group）ときに使う。先頭の 1000 件だけを数えると、パスの順で前のディレクトリに偏る
	All bool
}

func (e *Engine) Callers(ctx context.Context, word, dir, glob string, depth int) (CallersResult, error) {
	// 取り込みの閉包の印は、この問い合わせの中では 1 回だけ確かめる（visibility.go）
	ctx = withVisScope(ctx)
	return e.CallersWith(ctx, CallersOptions{Word: word, Dir: dir, Glob: glob, Depth: depth})
}

// callersMaxDepth は callers --depth の上限。
const callersMaxDepth = 5

// CallersWith は Callers に引数の読み取りなどの指定を足したもの。
func (e *Engine) CallersWith(ctx context.Context, o CallersOptions) (CallersResult, error) {
	res, err := e.callersWith(ctx, o)
	if err == nil && o.Depth > callersMaxDepth {
		// 黙って浅くしない
		res.Hint = joinNote(res.Hint, "--depth "+strconv.Itoa(o.Depth)+" is above the limit; callers were followed "+strconv.Itoa(callersMaxDepth)+" levels up at most")
	}
	return res, err
}

func (e *Engine) callersWith(ctx context.Context, o CallersOptions) (CallersResult, error) {
	word, dir, glob, depth := o.Word, o.Dir, o.Glob, o.Depth
	if word == "" {
		return CallersResult{}, errors.New("word is required")
	}
	depth = clamp(depth, 1, callersMaxDepth)
	res := CallersResult{Word: word, Depth: depth, Callers: []CallerNode{}}
	// C++ の修飾名は、囲みに合う定義のファイルを選んで NAME@FILE として引く
	word, scopeNote, scoped, err := e.resolveScoped(ctx, word)
	if err != nil {
		return res, err
	}
	// 索引のどこにも出てこない名前（綴りの誤り）は、木を探さずに答える
	if bare, _ := splitQualified(word); scoped == nil && e.absentName(ctx, bare) {
		res.Hint = e.unknownNameHint(bare, "symbol", nil)
		res.Unknown = true
		return res, nil
	}
	scopeCut := 0 // 修飾名で聞かれて、別の囲みを書いた呼び出しとして外した数
	name, defFile := splitQualified(word)
	visited := map[string]bool{name + "@" + defFile: true}
	l := e.linkageOf(ctx, name)
	annotate := defFile == "" && len(l.defs) > 1

	var expand func(w, wFile string, level int) ([]CallerNode, error)
	var grow func(nodes []CallerNode, callee string, level int) error
	// 同じ型とメンバーの表がいくつもある（curl の Curl_handler_*）ので、1 回の問い合わせの
	// 中でメンバーを呼ぶ所の検索を使い回す
	type memberCalls struct {
		sites  []search.CallSite
		unsure int
	}
	memberCache := map[string]memberCalls{}
	// 同じ名前の別の定義（main、static の init）を辿るときも、名前での呼び出し元の検索は
	// 同じなので、1 回の問い合わせの中で使い回す（gtags に無い名前は rg の全体の検索になる）
	type rawSites struct {
		sites     []search.CallSite
		engine    string
		truncated bool
		err       error
	}
	raw := map[string]rawSites{}
	// tableMember は辿っている表の名前 → 聞かれた関数が入っているメンバー。nestedMember は、
	// 表を入れた表の名前 → 中の表で関数が入っているメンバー（それを呼ぶ所だけを残す）
	tableMember := map[string]string{}
	nestedMember := map[string]string{}
	expanded := 0
	deadline := time.Now().Add(callersTimeBudget)
	ptrVar := false // 聞かれた名前が関数ポインタの変数だった
	expand = func(w, wFile string, level int) ([]CallerNode, error) {
		r, seen := raw[w]
		if !seen {
			limit := callerSitesCap
			if o.All && level == 1 {
				limit = callerSitesAllCap
			}
			r.sites, r.engine, r.truncated, r.err = e.callerSitesRaw(ctx, w, dir, glob, limit)
			var exp []search.CallSite
			r.sites, exp = splitExports(r.sites, w)
			if level == 1 {
				for _, s := range exp {
					res.Exported = append(res.Exported, ExportMark{Macro: exportMacro(s.Text, w), File: e.Rel(s.File), Line: s.CallLine})
				}
			}
			// 聞かれた名前が関数の外の関数ポインタの変数（フック）なら、呼び出し元はその変数を
			// 呼んでいる所（`(*ExecutorRun_hook)(...)`）。定義と extern の宣言は呼び出しではない
			if level == 1 && e.isPtrVar(ctx, w) {
				if ps, cut := e.ptrVarCallSites(ctx, w, dir, glob); len(ps) > 0 {
					r.sites, r.truncated = ps, r.truncated || cut
					ptrVar = true
				}
			}
			raw[w] = r
		}
		if r.err != nil {
			return nil, r.err
		}
		sites, engine, truncated := dropNameCollisions(dropShadowed(r.sites, w), w), r.engine, r.truncated
		if scoped != nil && level == 1 {
			// 修飾名で聞かれた段は、C のリンケージではなく呼び出しに書いた囲みで絞る。外した数は
			// Dropped（別のファイルの static に届く呼び出し）とは別に hint で言う
			var cut int
			sites, cut = scoped.keepCalls(sites)
			scopeCut += cut
		} else {
			var dropped int
			sites, dropped = e.visibleSites(ctx, w, wFile, sites)
			res.Dropped += dropped
		}
		sites = e.dropCompiledOut(ctx, sites)
		if res.Engine == "" {
			res.Engine = engine
		}
		if truncated {
			res.Truncated = true
			if level == 1 {
				res.Cap = callerSitesCap
				if o.All {
					res.Cap = callerSitesAllCap
				}
			}
		}
		nodes := make([]CallerNode, 0, len(sites))
		for _, s := range sites {
			n := CallerNode{
				Func: s.Func, File: e.Rel(s.File), Line: s.Line, CallLine: s.CallLine,
				Indirect: s.Indirect, Table: s.Table, Grammar: s.Grammar, Text: strings.TrimSpace(s.Text),
				MoreCalls: moreCalls(s),
			}
			if s.Func == "" {
				// 関数の外の #define の本体の中（`#define IS_EXT2_SB(sb) ((sb)->s_type == &ext2_fs_type)`）は
				// 登録ではなく、マクロが名前を使っているだけ
				if d, ok := macroAt(s.File, s.CallLine); ok {
					n.Define = d.Name
				}
			}
			if ptrVar && level == 1 {
				n.Through = w // 関数ポインタの変数を通して呼んでいる
			}
			if annotate && level == 1 {
				f, sure := e.reachesSure(ctx, l, n.File)
				if f != "" && !sure {
					f += "?" // 外部リンケージの定義が複数。近さで選んだだけ
				}
				n.Reaches = f
			}
			nodes = append(nodes, n)
		}
		// 入れ子の表（表を入れた表）を名前で使う関数のうち、関数の入っているメンバーを
		// 呼んでいないもの（`&cbs[id]` を取って大きさを比べるだけ、別のメンバーを呼ぶ）は外す
		if m, ok := nestedMember[w]; ok {
			kept := nodes[:0]
			for _, n := range nodes {
				if n.Func == "" || n.Table || n.Grammar || callsMember(e.Abs(n.File), n.CallLine, m) {
					kept = append(kept, n)
					continue
				}
				res.TableUsers++
			}
			nodes = kept
		}
		// 辿っている表を名前で使う関数は、関数の入っているメンバーを通す所だけを上へ辿る
		// （impact と同じ決まり。tableuse.go）
		if m, ok := tableMember[w]; ok && m != "" {
			if _, nested := nestedMember[w]; !nested {
				nodes = e.keepTableCalls(nodes, w, m, &res)
			}
		}
		// 本体で w を呼んでいるマクロ（ラッパー）を呼んでいる所。問われた名前でだけ見る
		// （上の段ごとに探すと、深さ 2 で呼び出し元の数だけ検索が増える）。直接の呼び出し元が
		// 多い関数（kfree）に足しても雑音になるだけなので、少ないときだけ探す
		var msites []search.CallSite
		var mvia []string
		if level == 1 && len(sites) < macroCallersBelow {
			var cut bool
			msites, mvia, cut = e.macroCallerSites(ctx, w, dir, glob)
			res.MacroCut = res.MacroCut || cut
		}
		for i, s := range msites {
			if e.onlyBuilt(ctx) && e.compiledOut(ctx, s.File, s.CallLine) {
				countDropped(ctx, 1)
				continue
			}
			n := CallerNode{
				Func: s.Func, File: e.Rel(s.File), Line: s.Line, CallLine: s.CallLine,
				ViaMacro: mvia[i], Text: strings.TrimSpace(s.Text),
			}
			dup := false
			for _, x := range nodes {
				if x.Func == n.Func && x.File == n.File && x.CallLine == n.CallLine {
					dup = true
				}
			}
			if !dup {
				nodes = append(nodes, n)
			}
		}
		return nodes, grow(nodes, w, level)
	}
	// grow は1段ぶんの行を、上へ辿る。表の行には、その表のメンバーを通して呼んでいる所を
	// 子として付ける（深さの上限に達していても付ける: 実質的には直接の呼び出し元のため）
	grow = func(nodes []CallerNode, callee string, level int) error {
		for i := range nodes {
			n := &nodes[i]
			key := n.Func + "@" + n.File
			// 名前の取れない表（`DEFINE_SCHED_CLASS(fair) = {` のようにマクロで宣言）でも、
			// `.m = f` のメンバーの名前を持つ struct がツリーに 1 つだけなら型はそれに決まる
			// メンバーの名前が 1 つに決まらなくても、宣言のマクロを展開すれば型と表の名前が分かる
			if n.Func == "" && !n.Table {
				// `static int (*tbl[2])(int) = { f, g };` は、走査器が表の名前を読めない
				if name := ptrArrayDecl(e.Abs(n.File), n.CallLine); name != "" && e.isPtrVar(ctx, name) {
					n.Func, n.Table = name, true
				}
			}
			tableName := n.Func
			if n.Func == "" && !n.Table {
				if slot, ok := e.uniqueMemberSlot(n.Text, callee); ok {
					n.Table, n.Slot = true, &slot // 名前は空のまま（上へは辿らない）
				} else if d := declAboveIn(e.Abs(n.File), n.CallLine); d > 0 {
					if slot, ok := e.tableSlot(e.Abs(n.File), d, n.CallLine, callee); ok {
						n.Table, n.Slot = true, &slot
					}
				}
				if n.Table {
					_, tableName = e.tableDecl(e.Abs(n.File), declAboveIn(e.Abs(n.File), n.CallLine))
				}
			}
			if n.Table {
				if m, inner := tableMember[callee]; inner {
					// 表 callee を入れた表。呼び出しは中の表のメンバー m を通る
					nestedMember[tableName] = m
					tableMember[tableName] = m
				}
				slot, ok := Slot{}, false
				if n.Slot != nil {
					slot, ok = *n.Slot, true
				} else {
					slot, ok = e.tableSlot(e.Abs(n.File), n.Line, n.CallLine, callee)
				}
				if ok {
					n.Slot = &slot
					if _, seen := tableMember[tableName]; !seen {
						tableMember[tableName] = slot.Member
					}
					ck := slot.Struct + "." + slot.Member + "@" + tableName
					got, seen := memberCache[ck]
					if !seen {
						got.sites, got.unsure = e.memberCallSites(ctx, slot, tableName)
						memberCache[ck] = got
						res.Unsure += got.unsure
					}
					sites := e.dropCompiledOut(ctx, got.sites)
					var through []CallerNode
					for _, s := range sites {
						through = append(through, CallerNode{
							Func: s.Func, File: e.Rel(s.File), Line: s.Line, CallLine: s.CallLine,
							Indirect: true, Through: "." + slot.Member, Text: s.Text,
						})
					}
					if level < depth {
						if err := grow(through, n.Func, level+1); err != nil {
							return err
						}
					}
					n.Callers = append(n.Callers, through...)
				} else if n.Func != "" && e.isPtrVar(ctx, n.Func) {
					// 関数ポインタの配列（`PARSE_FN tbl[] = { f, g };`）。要素を呼んでいる所
					own := e.staticVarFile(ctx, n.Func, e.Abs(n.File))
					ck := "[]@" + n.Func
					got, seen := memberCache[ck]
					if !seen {
						got.sites, _ = e.ptrVarCallSites(ctx, n.Func, "", "")
						memberCache[ck] = got
					}
					var through []CallerNode
					for _, s := range e.dropCompiledOut(ctx, got.sites) {
						if own != "" && !exactFile(s.File, own) {
							continue
						}
						through = append(through, CallerNode{
							Func: s.Func, File: e.Rel(s.File), Line: s.Line, CallLine: s.CallLine,
							Indirect: true, Through: n.Func + "[]", Text: s.Text,
						})
					}
					if level < depth {
						if err := grow(through, n.Func, level+1); err != nil {
							return err
						}
					}
					n.Callers = append(n.Callers, through...)
				}
			}
			// 外す関数（unregister_filesystem）に渡しているだけの関数は、呼び出しにつながらない
			if n.Indirect && !n.Table && n.Func != "" && n.Through == "" && !n.Grammar {
				n.Teardown = teardownPass(e.Abs(n.File), n, callee)
			}
			// 関数を引数として渡している行なら、受け取った関数がその引数を呼んでいる行を付ける
			if n.Indirect && !n.Table && n.Func != "" && n.Through == "" && n.Teardown == "" && !n.Grammar {
				g, k, ok := passedAt(n.Text, callee)
				if !ok {
					g, k, ok = passedAt(callTextAround(e.Abs(n.File), n.CallLine), callee)
				}
				if ok {
					for _, pc := range e.paramCalls(ctx, g, k, n.File) {
						n.Callers = append(n.Callers, CallerNode{
							Func: pc.fn, File: pc.file, Line: pc.defLine, CallLine: pc.callLine,
							Indirect: true, Param: k, Relay: pc.relay, Text: pc.text,
						})
					}
				}
			}
			if n.Func != "" && !n.Table && !n.Grammar {
				n.WrittenBy = e.writtenBy(ctx, n.Func, n.File, n.Line)
			}
			// 表を返すだけの関数（`return &heapam_methods;`）は、関数の入っているメンバーを
			// 自分で呼んでいなければ呼び出しの道ではない。上へは辿らない（辿ると、表を返す関数の
			// 呼び出し元が、比べるだけの所まで呼び出し元のように並ぶ）。登録の関数に渡す所は、
			// 誰が登録するかを見せるので辿る
			tableUse := n.tableUse
			if m, ok := tableMember[callee]; ok && !tableUse && n.Indirect && !n.Table && n.Func != "" &&
				n.Through == "" && n.Define == "" && n.Teardown == "" && !n.Grammar &&
				returnsTable(n.Text, callee) {
				tableUse = !callsMember(e.Abs(n.File), n.CallLine, m)
			}
			switch {
			case n.Define != "":
				n.Stop = "define"
			case n.Func == "":
				n.Stop = "registration"
			case n.Grammar:
				n.Stop = "grammar"
			case n.Teardown != "":
				n.Stop = "teardown"
			case n.WrittenBy != "":
				n.Stop = "macro_written"
			case tableUse:
				n.Stop = "table_use"
			case level >= depth:
				if depth > 1 {
					n.Stop = "depth"
				}
			case visited[key]:
				n.Stop = "visited"
			case expanded >= callersExpandMax || time.Now().After(deadline):
				// 呼び出し元が何百もある名前（STACK_OF のような誤って関数と見なされたマクロ）を
				// 全部上へ辿ると数分かかる。上限で止め、絞り方を言う
				n.Stop = "fanout"
				res.Fanout = true
			default:
				visited[key] = true
				expanded++
				// 呼び出し元の関数は、呼び出しのあるファイルで定義されている
				sub, err := expand(n.Func, n.File, level+1)
				if err != nil {
					return err
				}
				if n.Table {
					// 表のメンバーを通して呼ぶ所（n.Callers）を先に並べ、名前での使用のうち同じ
					// 関数の行は重ねない
					n.Callers = append(n.Callers, dropSameFuncs(sub, n.Callers)...)
				} else {
					n.Callers = append(sub, n.Callers...)
				}
				if len(n.Callers) == 0 {
					n.Stop = "no_callers"
					if n.Table {
						n.Stop = "unused_table"
					}
				}
			}
		}
		return nil
	}
	// ## で名前を作るマクロの検索（呼び出し元が名前で 1 つも無いときに使う）は、木を何度か
	// 読むので、名前での検索と並べて始めておく。呼び出し元が見つかれば止める
	// 索引に参照のある名前は、たいてい呼び出し元が見つかるので先には始めない（索引の答えは
	// 名前での検索が使い回す）
	pctx, stopPaste := context.WithCancel(ctx)
	defer stopPaste()
	var pasted chan []CallerNode
	if refs, ok := search.GtagsRawRefLines(ctx, name, e.Root); !ok || len(refs) == 0 {
		pasted = make(chan []CallerNode, 1)
		go func() { pasted <- e.pastedCallers(pctx, name) }()
	}
	top, err := expand(name, defFile, 1)
	if err != nil {
		return res, err
	}
	if len(top) > 0 {
		stopPaste()
	} else if ctx.Err() == nil {
		if pasted == nil {
			top = e.pastedCallers(ctx, name)
		} else {
			top = <-pasted
		}
	}
	e.noteCallers(ctx, top)
	if o.Held {
		e.noteHeld(ctx, top)
		res.Held = true
		res.Asserts = e.assertedLocks(ctx, name)
	}
	res.Locked = strings.HasSuffix(name, "_locked")
	res.CompiledOut = droppedBuilt(ctx)
	argNote := ""
	if o.Arg > 0 {
		res.Arg = o.Arg
		res.Args = e.noteArgs(top, name, o.Arg)
		if len(res.Args) == 0 && len(top) > 0 {
			// 黙って引数の列を落とさない（--arg 99 は、どの呼び出しもそこまで渡していない）
			argNote = "no argument #" + strconv.Itoa(o.Arg) + " was read from these rows (a use through a pointer passes none, and a call with fewer arguments has none; arguments count from 1)"
		}
		e.noteArgValues(ctx, top, res.Args)
		if o.Value != "" {
			res.Value = o.Value
			top, res.Matched, res.ValueUnread = e.filterArgValue(ctx, top, o.Value)
		}
	} else if o.Value != "" {
		return res, errors.New("--value needs --arg N (the argument to compare)")
	}
	res.Callers = top
	if ptrVar {
		res.Hint = name + " is a function-pointer variable: these are the calls through it; `targets " + name + "` lists the functions stored in it"
	}
	// 全部の行が同じ定義に届くとみなしたなら、行ごとに書かず 1 回だけ言う
	if annotate {
		same := ""
		uniform := len(top) > 0
		for _, n := range top {
			if n.Reaches == "" || (same != "" && n.Reaches != same) {
				uniform = false
				break
			}
			same = n.Reaches
		}
		if uniform {
			for i := range top {
				top[i].Reaches = ""
			}
			res.Hint = "'" + name + "' has " + strconv.Itoa(len(l.defs)) + " definitions; every call here was taken to reach " + strings.TrimSuffix(same, "?")
			if strings.HasSuffix(same, "?") {
				res.Hint += " (a guess by directory: the linker decides)"
			}
			res.Hint += ". Ask for another with " + name + "@FILE"
			annotate = false
		}
	}
	// どの定義に届くかの hint は、上限で止めたことの hint と並べて残す
	reach := res.Hint
	switch {
	case res.Fanout:
		res.Hint = "stopped walking up (" + strconv.Itoa(callersExpandMax) + " functions or 20s; rows marked [not walked]); narrow with --dir or --glob, or ask for one caller at a time"
	case res.Truncated && res.Engine == "gtags":
		// 索引は全部の参照を返している。切ったのは一覧の上限で、索引の順（パスの順）の先頭から
		// 取ったもの
		switch {
		case res.Cap == 0:
			res.Hint = "callers further up were capped at " + strconv.Itoa(callerSitesCap) + " per function, so the upper levels are a sample; narrow with --dir/--glob"
		case o.All:
			res.Hint = "more than " + strconv.Itoa(res.Cap) + " calling functions: even the counts are of the first " + strconv.Itoa(res.Cap) + " by path; narrow with --dir/--glob"
		default:
			res.Hint = "more than " + strconv.Itoa(res.Cap) + " calling functions: the list is the first " + strconv.Itoa(res.Cap) + " by path (a sample that leans to the first directories), not every caller; narrow with --dir/--glob, or count every call site by place with --group dir"
		}
	case res.Truncated:
		res.Hint = "the caller list was capped by the text-scan fallback, so this is a sample; build a gtags index (`ctrail index`) for every caller, or narrow with --dir/--glob"
	case annotate:
		res.Hint = "'" + name + "' has " + strconv.Itoa(len(l.defs)) + " definitions; each row says which one it reaches (a trailing ? is a guess by directory: the linker decides). Ask for one with " + name + "@FILE"
	}
	if reach != "" && res.Hint != reach {
		res.Hint = reach + "; " + res.Hint
	}
	if res.TableOther > 0 {
		cut := strconv.Itoa(res.TableOther) + " function(s) that use " + strings.Join(res.TableOtherIn, ", ") + " only through other members than the one holding " + name + " were left out (they cannot reach it; `refs " + res.TableOtherIn[0] + "` lists them)"
		if res.Hint != "" {
			cut = res.Hint + "; " + cut
		}
		res.Hint = cut
	}
	if res.TableUsers > 0 {
		cut := strconv.Itoa(res.TableUsers) + " function(s) that use a table of tables by name without calling the member that holds " + name + " were left out (`refs TABLE` lists them)"
		if res.Hint != "" {
			cut = res.Hint + "; " + cut
		}
		res.Hint = cut
	}
	if argNote != "" {
		res.Hint = joinWhy(argNote, res.Hint)
	}
	if scopeNote != "" {
		if scopeCut > 0 {
			scopeNote += "; " + strconv.Itoa(scopeCut) + " call(s) written with another scope were left out"
		}
		res.Hint = joinWhy(scopeNote, res.Hint)
	}
	if len(res.Asserts) > 0 {
		res.Hint = joinWhy(name+" asserts that its caller holds "+strings.Join(res.Asserts, ", ")+
			"; a caller marked none seen takes it higher up (--depth 2) or is worth a look", res.Hint)
	}
	if o.Held && depth == 1 && len(res.Asserts) == 0 {
		for _, n := range top {
			if n.Func != "" && !n.Table && len(n.Held) == 0 {
				// 上の段の呼び出し元が持っているロックは、上の段を辿ったときだけ運ぶ
				h := "a caller with no lock seen may still run under a lock its own callers hold: --depth 2 carries those down"
				if res.Hint == "" {
					res.Hint = h
				} else {
					res.Hint = joinWhy(res.Hint, h)
				}
				break
			}
		}
	}
	// ビルドの設定で行を全部切ったなら、名前はツリーに出てくる（索引に定義が無くても）
	if len(res.Callers) == 0 && res.Hint == "" && res.CompiledOut == 0 {
		res.Hint = e.unknownSymbol(ctx, name)
		res.Unknown = res.Hint != ""
	}
	e.callerNameLines(res.Callers)
	return res, nil
}

// ---- callees ----

// Callee は呼び出し先の1件。
type Callee struct {
	Name     string `json:"name"`
	CallLine int    `json:"call_line"`
	Kind     string `json:"kind,omitempty"`
	Def      *Loc   `json:"def,omitempty"` // 一番それらしい定義
	Defs     int    `json:"defs"`          // 定義の候補の数
	// Confidence は Def の確かさ。low は「違う定義を選んでいるかもしれない」
	Confidence string `json:"confidence"`
	// Why は、選んだ定義に呼び出しが届くとリンケージの規則と取り込みで言えないときの理由。
	// 候補の数や近さ（Confidence の順位の側）とは別に、届くかの確かさを言う
	Why string `json:"why,omitempty"`
	// NotVisible は、選んだ定義がこの呼び出しからは見えないこと（ほかのファイルの static、
	// 取り込みの見えないヘッダーの static）。辿る先にはしない
	NotVisible  bool `json:"not_visible,omitempty"`
	Macro       bool `json:"macro,omitempty"`
	NonCallable bool `json:"non_callable,omitempty"`
	Trivial     bool `json:"trivial,omitempty"`
	Near        bool `json:"near,omitempty"`
	Follow      bool `json:"follow,omitempty"` // 辿れる（マクロでも型でも汎用品でもない）
	// Worth は読みに行く価値があること（Follow のうち、ログ・エラーの文の組み立てや
	// ヘッダーの数行の取り出しでないもの。一覧の *）。Interest はその点数（interest.go）
	Worth    bool     `json:"worth,omitempty"`
	Interest int      `json:"interest,omitempty"`
	Text     string   `json:"text,omitempty"`
	Cond     *Cond    `json:"cond,omitempty"` // 呼び出しの行を囲む #if
	When     []string `json:"when,omitempty"` // 呼び出しの行が実行される条件
	Sig      string   `json:"sig,omitempty"`  // --info のときの、呼び出し先のシグネチャ
	// ViaMacro は、マクロの本体で呼んでいる関数であること（呼んでいるのはそのマクロ）
	ViaMacro string `json:"via_macro,omitempty"`
	// Via は、関数の中の関数ポインタ（この名前の変数）を通して呼ばれること。
	// その変数に入れている関数を行き先として並べたもの
	Via string `json:"via,omitempty"`
	// Param は、呼んでいるのが関数の引数（関数ポインタ）で、中で入れている所が無いこと。
	// 何番目の引数か（1 始まり）。行き先は呼び出し元が渡す値で決まる
	Param int `json:"param,omitempty"`
	// From は、ローカルの関数ポインタに入れている値が関数の名前ではないとき、その出どころ
	// （"the return value of get_callback"、"s->info_callback"）
	From     []string       `json:"from,omitempty"`
	Preview  string         `json:"preview,omitempty"`
	Stop     string         `json:"stop,omitempty"`
	Children []Callee       `json:"children,omitempty"`
	Indirect []IndirectCall `json:"indirect,omitempty"`
}

// IndirectCall は関数ポインタ経由の呼び出し（s->method->read(...) など）。
// メンバー名で定義を引くと同名の別関数に当たるので、名前では解決しない。行き先は
// targets と同じく、そのメンバー（または変数）に入れている所から引く。
type IndirectCall struct {
	Name     string `json:"name"`
	CallLine int    `json:"call_line"`
	Receiver string `json:"receiver,omitempty"`
	Text     string `json:"text,omitempty"`
	// Pointer は、メンバーではなく関数の外の関数ポインタの変数（フック）を呼んでいること
	Pointer bool `json:"pointer,omitempty"`
	// Struct はメンバーの持ち主の型、Table は受け手が名前の付いた表のときその名前
	Struct string `json:"struct,omitempty"`
	Table  string `json:"table,omitempty"`
	// Resolved は行き先を引いたこと（引かなかったときは Targets も Total も空）
	Resolved bool `json:"resolved,omitempty"`
	// Targets は行き先の最初の数件、Total はその総数、Untyped は型を辿れずに数えた件数
	Targets []string `json:"targets,omitempty"`
	Total   int      `json:"total,omitempty"`
	Untyped int      `json:"untyped,omitempty"`
}

const (
	calleesIndirectMax  = 8 // 1 回の callees で行き先を引く関数ポインタの呼び出しの数
	calleesTargetSample = 5 // 行き先を名前で見せる数
)

type CalleesOptions struct {
	Word string
	File string
	Line int
	// EndLine を Line より後ろにすると、関数ではなく Line〜EndLine の行だけを見る。
	// 走査器が関数を認識できないとき（マクロで定義された関数、#ifdef でブレースの
	// 対応が崩れる関数）の出口で、1 つの分岐や case だけを見るのにも使う
	EndLine    int
	Depth      int
	KeepMacros bool
	KeepTypes  bool
	Preview    int  // 0 = 付けない。各呼び出し先の本体の先頭 N 行
	Info       bool // 辿る価値のある呼び出し先にシグネチャを付ける
}

type CalleesResult struct {
	Caller    string         `json:"caller,omitempty"`
	File      string         `json:"file"`
	Line      int            `json:"line"`
	EndLine   int            `json:"end_line,omitempty"` // 行の範囲だけを見たとき
	Depth     int            `json:"depth"`
	Callees   []Callee       `json:"callees"`
	Indirect  []IndirectCall `json:"indirect,omitempty"`
	Excluded  Excluded       `json:"excluded"`
	Truncated bool           `json:"truncated,omitempty"`
	// CompiledOut はビルドの設定で切れているとして落とした呼び出しの数（only-built）
	CompiledOut int `json:"compiled_out,omitempty"`
}

// Excluded は既定で落とした呼び出し先の名前。本当に捨ててよいかを名前で確かめられるように。
type Excluded struct {
	Macros      []string `json:"macros,omitempty"`
	NonCallable []string `json:"non_callable,omitempty"`
}

// Callees は関数の中から呼んでいるものを、定義と確かさを付けて返す。
// 既定でマクロと呼び出せない名前（型・メンバー）は落とし、落とした名前は Excluded に残す。
func (e *Engine) Callees(ctx context.Context, o CalleesOptions) (CalleesResult, error) {
	// 取り込みの閉包の印は、この問い合わせの中では 1 回だけ確かめる（visibility.go）
	ctx = withVisScope(ctx)
	file, line := o.File, o.Line
	if file == "" || line < 1 {
		if o.Word == "" {
			return CalleesResult{}, errors.New("pass a function name, or file and line")
		}
		loc, err := e.ResolveFunc(ctx, o.Word)
		if err != nil {
			return CalleesResult{}, err
		}
		file, line = loc.File, loc.Line
	}
	// C++ の修飾名なら、自分（再帰）を外すのに使う名前は最後の名前（呼び出しの名前と比べる）
	if w, _ := splitQualified(o.Word); strings.Contains(w, "::") {
		o.Word = w[strings.LastIndex(w, "::")+2:]
	}
	depth := clamp(o.Depth, 1, 5)
	abs := e.Abs(file)
	res := CalleesResult{File: e.Rel(abs), Line: line, Depth: depth}
	if o.EndLine > line {
		res.EndLine = o.EndLine
	}

	level, name, truncated, err := e.calleeLevel(ctx, abs, line, o.EndLine, o.Word, o, &res.Excluded, true)
	if err != nil {
		return res, err
	}
	res.Caller = name
	// FILE:LINE で関数の中の行を渡されても、見出しは def と同じ定義の行（名前の行）にする
	if res.EndLine == 0 {
		if lines, err := search.CachedLines(abs); err == nil {
			for _, fr := range search.CachedFunctionRanges(abs) {
				if fr.Start <= line && line <= fr.End && fr.Name == name && !fr.Table {
					res.Line = signatureNameLine(lines, fr)
				}
			}
		}
	}
	res.Truncated = truncated
	res.Callees = level.direct
	res.Indirect = level.indirect

	visited := map[string]bool{name + "@" + res.File: true}
	if depth > 1 {
		for i := range res.Callees {
			e.expandCallee(ctx, &res.Callees[i], depth, 1, visited, o)
		}
	}
	if o.Preview > 0 {
		e.attachPreviews(res.Callees, clamp(o.Preview, 1, 30))
	}
	e.noteCallees(ctx, res.File, res.Callees)
	e.rankCallees(res.Callees, res.File)
	if e.onlyBuilt(ctx) {
		res.Callees = pruneCallees(ctx, res.Callees)
		kept := res.Indirect[:0:0]
		for _, ic := range res.Indirect {
			if e.compiledOut(ctx, res.File, ic.CallLine) {
				countDropped(ctx, 1)
				continue
			}
			kept = append(kept, ic)
		}
		res.Indirect = kept
		res.CompiledOut = droppedBuilt(ctx)
	}
	if o.Info {
		var walk func([]Callee)
		walk = func(cs []Callee) {
			for i := range cs {
				if cs[i].Def != nil && cs[i].Follow {
					cs[i].Sig, _ = signatureAt(e.Abs(cs[i].Def.File), cs[i].Def.Line, cs[i].Kind)
				}
				walk(cs[i].Children)
			}
		}
		walk(res.Callees)
	}
	if res.Callees == nil {
		res.Callees = []Callee{}
	}
	return res, nil
}

type calleeSet struct {
	direct   []Callee
	indirect []IndirectCall
}

// calleeLevel は1段ぶんの呼び出し先を取り、定義を引いて判定を付け、絞り込む。
// resolve のとき、関数ポインタを通す呼び出しの行き先を targets と同じ決め方で引く
// （上限 calleesIndirectMax 件。深い段では引かない: 1 件ごとに代入の検索になる）。
func (e *Engine) calleeLevel(ctx context.Context, absFile string, line, endLine int, self string, o CalleesOptions, ex *Excluded, resolve bool) (calleeSet, string, bool, error) {
	var hits []search.CalleeHit
	var funcName string
	var truncated bool
	var err error
	if endLine > line {
		hits, truncated, err = search.FindCalleesInRange(absFile, line, endLine, e.Root)
		// 範囲を囲む関数を自分とみなす（見出しの行を含めたときに自分を数えない）
		if lines, lerr := search.CachedLines(absFile); lerr == nil {
			for _, fr := range search.FunctionRanges(lines) {
				if fr.Start <= line && line <= fr.End {
					funcName = fr.Name
				}
			}
		}
	} else {
		hits, funcName, truncated, err = search.FindCallees(ctx, absFile, line, e.Root)
	}
	if err != nil {
		return calleeSet{}, "", false, err
	}
	if self == "" {
		self = funcName
	}
	var set calleeSet
	var direct []search.CalleeHit
	for _, h := range hits {
		if h.Indirect {
			set.indirect = append(set.indirect, IndirectCall{Name: h.Name, CallLine: h.CallLine, Receiver: h.Receiver, Text: strings.TrimSpace(h.Text)})
			continue
		}
		if h.Name == self {
			continue
		}
		direct = append(direct, h)
	}
	callerRel := e.Rel(absFile)
	enriched := make([]Callee, len(direct))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, h := range direct {
		wg.Add(1)
		go func(i int, h search.CalleeHit) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c := e.enrichCallee(ctx, h.Name, absFile, callerRel)
			c.CallLine = h.CallLine
			c.Text = strings.TrimSpace(h.Text)
			enriched[i] = c
		}(i, h)
	}
	wg.Wait()
	// 呼んでいる名前が関数の引数やローカル変数なら、関数ポインタを通した呼び出し。
	// 同名の関数があっても、C ではその変数が隠す。入れている関数を行き先にする
	var resolved []Callee
	sc := scopeAt(absFile, line)
	lo, hi := sc.start, sc.end
	if endLine > line {
		lo, hi = line, endLine
	}
	// `(*fp)(x)` の古い呼び方は `名前(` の形をしていないので、走査器が拾わない。ここで足す
	enriched = append(enriched, e.derefCalls(ctx, sc, lo, hi, enriched)...)
	ptrSeen := map[string]bool{}
	for _, c := range enriched {
		if c.Trivial {
			resolved = append(resolved, c)
			continue
		}
		if !sc.isLocal(c.Name) {
			// 関数の外の関数ポインタの変数（フック）を呼んでいる。行き先はその変数への代入から引く
			if (c.Kind == "" || varKinds[c.Kind]) && e.isPtrVar(ctx, c.Name) {
				if !ptrSeen[c.Name] {
					ptrSeen[c.Name] = true
					set.indirect = append(set.indirect, IndirectCall{Name: c.Name, CallLine: c.CallLine, Text: c.Text, Pointer: true})
				}
				continue
			}
			resolved = append(resolved, c)
			continue
		}
		targets, param := e.pointerTargets(ctx, sc, c.Name)
		from := pointerSources(sc, c.Name)
		for _, t := range e.copiedTargets(ctx, absFile, sc, c.Name) {
			if !slices.Contains(targets, t) {
				targets = append(targets, t)
			}
		}
		// 同じローカル変数を何度も呼ぶ（`cb(s, START)` と `cb(s, EXIT)`）。走査器は名前ごとに
		// 最初の行だけを返すので、呼んでいる行を全部並べる
		calls := localCallLines(sc, lo, hi, c.Name)
		if len(calls) == 0 {
			calls = []int{c.CallLine}
		}
		for _, cl := range calls {
			text := c.Text
			if cl != c.CallLine && cl >= 1 && cl <= len(sc.lines) {
				text = strings.TrimSpace(sc.lines[cl-1])
			}
			switch {
			case len(targets) > 0:
				for _, t := range targets {
					tc := e.enrichCallee(ctx, t, absFile, callerRel)
					tc.CallLine, tc.Text, tc.Via, tc.From = cl, text, c.Name, from
					if (len(targets) > 1 || len(from) > 0) && tc.Confidence == "high" {
						tc.Confidence = "medium" // どれが入っているかは実行のときに決まる
					}
					resolved = append(resolved, tc)
				}
			case param > 0 && len(from) == 0:
				resolved = append(resolved, Callee{Name: c.Name, CallLine: cl, Text: text, Kind: "param", Param: param, Confidence: "low"})
			default:
				// ローカル変数だが、入れているのが関数の名前ではない（関数の戻り値、構造体から
				// 取り出した値）。出どころを言う
				resolved = append(resolved, Callee{Name: c.Name, CallLine: cl, Text: text, Kind: "local", Confidence: "low", From: from})
			}
		}
	}
	// マクロの本体で呼んでいる関数を、そのマクロを通した呼び出し先として足す
	var viaMacro []Callee
	for _, c := range resolved {
		if !c.Macro || c.Def == nil {
			continue
		}
		for _, fn := range e.macroCallees(ctx, c.Name, *c.Def) {
			if fn == self {
				continue
			}
			mc := e.enrichCallee(ctx, fn, absFile, callerRel)
			mc.CallLine, mc.Text, mc.ViaMacro = c.CallLine, c.Text, c.Name
			viaMacro = append(viaMacro, mc)
		}
	}
	resolved = append(resolved, viaMacro...)
	for _, c := range resolved {
		switch {
		case c.Macro && !o.KeepMacros:
			if ex != nil {
				ex.Macros = append(ex.Macros, c.Name)
			}
		case c.NonCallable && !o.KeepTypes:
			if ex != nil {
				ex.NonCallable = append(ex.NonCallable, c.Name)
			}
		default:
			set.direct = append(set.direct, c)
		}
	}
	if resolve {
		e.resolveIndirect(ctx, absFile, set.indirect)
	}
	return set, self, truncated, nil
}

// resolveIndirect は関数ポインタを通す呼び出しの行き先を、targets と同じ決め方で引いて
// 数と最初の数件を付ける（メンバーは代入と表から、関数の外の変数はその変数への代入から）。
// 定義は引かない（行き先ごとに索引を引くと、行き先が数十ある呼び出しで秒単位になる）。
func (e *Engine) resolveIndirect(ctx context.Context, absFile string, ics []IndirectCall) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	rel := e.Rel(absFile)
	for i := range ics {
		if i == calleesIndirectMax {
			break
		}
		wg.Add(1)
		go func(ic *IndirectCall) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			names, err := e.indirectTargetNames(ctx, rel, ic)
			if err != nil {
				return
			}
			ic.Resolved, ic.Total = true, len(names)
			if len(names) > calleesTargetSample {
				names = names[:calleesTargetSample]
			}
			ic.Targets = names
		}(&ics[i])
	}
	wg.Wait()
}

// indirectTargetNames は関数ポインタを通す呼び出し ic（rel のファイルにある）の行き先の
// 名前を全部返す。メンバーなら targets と同じ決め方で、関数の外の変数ならその変数への
// 代入から。ic の Struct・Table・Untyped も埋める。
func (e *Engine) indirectTargetNames(ctx context.Context, rel string, ic *IndirectCall) ([]string, error) {
	var names []string
	if ic.Pointer {
		ts, _, err := e.ptrVarTargets(ctx, ic.Name, e.Root, e.Abs(rel), false)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			names = append(names, t.Func)
		}
		sort.Strings(names)
		return names, nil
	}
	t, err := e.Targets(ctx, TargetsOptions{File: rel, Line: ic.CallLine, Member: ic.Name, noDefs: true})
	if err != nil {
		return nil, err
	}
	ic.Struct, ic.Table, ic.Untyped = t.Struct, t.Table, len(t.Untyped)
	for _, x := range t.Targets {
		names = append(names, x.Func)
	}
	return names, nil
}

// enrichCallee は呼び出し先の名前に定義と判定を付ける。
//
// 確かさ（confidence）は選んだ定義をどれだけ信じてよいか:
//   - high: 候補が1つ / 呼び出し元と同じディレクトリ / 次点と明確に離れている
//   - medium: 関数の定義が優位だが、近さでは決まらない
//   - low: 定義が無い、または同名の候補があちこちに散っている
//
// 名前で汎用品と分かるもの（spin_lock、le64_to_cpu など）は定義を引かない。
// 引くと tools/ の下の同名関数のような偽の定義を拾う。
func (e *Engine) enrichCallee(ctx context.Context, name, callerAbs, callerRel string) Callee {
	c := Callee{Name: name, Confidence: "low"}
	if likelyTrivial(name, "") {
		c.Trivial = true
		return c
	}
	r, err := e.Definition(ctx, name, callerAbs, "")
	if err != nil {
		r = DefResult{}
	}
	hits := r.Hits
	c.Defs = len(hits)
	allDefine, allNonCallable := len(hits) > 0, len(hits) > 0
	for _, h := range hits {
		if h.Kind != "define" {
			allDefine = false
		}
		if !nonCallableKinds[h.Kind] {
			allNonCallable = false
		}
	}
	// 近さ込みの順位で並べ直す（Definition の並びは種類が先）
	best, second := -1, -1
	for i, h := range hits {
		s := rankDef(h.Kind, h.File, callerRel)
		if best < 0 || s > rankDef(hits[best].Kind, hits[best].File, callerRel) {
			second = best
			best = i
		} else if second < 0 || s > rankDef(hits[second].Kind, hits[second].File, callerRel) {
			second = i
		}
	}
	switch {
	case len(hits) == 0:
		c.Confidence = "low"
	case len(hits) == 1:
		c.Confidence = "high"
	default:
		top := rankDef(hits[best].Kind, hits[best].File, callerRel)
		next := rankDef(hits[second].Kind, hits[second].File, callerRel)
		switch {
		case top >= 1000, top-next >= 100:
			c.Confidence = "high"
		case top >= 100:
			c.Confidence = "medium"
		}
	}
	// 順位と候補の数は「どれを選ぶか」で、選んだ定義に呼び出しが届くかは別に確かめる。
	// 候補が 1 つでも、ほかのファイルの static や取り込んでいないヘッダーの static には
	// 届かない（reachesWhy と同じ規則）
	if own := ownStatic(e, hits, callerRel); own >= 0 {
		// 呼び出しのあるファイルの static には、リンケージの規則で必ず届く（同じディレクトリの
		// ほかのファイルの同名の static と近さの点数が並んでも、こちら）
		best, c.Confidence = own, "high"
	} else if best >= 0 && hits[best].Kind == "func" {
		if vis, why := e.defVisible(ctx, hits[best].File, hits[best].Line, callerRel); vis != visSure {
			c.Why = why
			switch vis {
			case visNo:
				c.Confidence, c.NotVisible = "low", true
				// 見える関数の定義がほかにあれば、そちらに届くとみる（確かとはしない）
				if alt := e.visibleAlt(ctx, hits, best, callerRel); alt >= 0 {
					c.Why = "the nearest definition is not visible here: " + why + "; " + hits[alt].File + " was assumed"
					best, c.Confidence, c.NotVisible = alt, "medium", false
				}
			case visMaybe:
				if c.Confidence == "high" {
					c.Confidence = "medium"
				}
			}
		}
	}
	if best >= 0 {
		h := hits[best]
		c.Kind = h.Kind
		c.Def = &Loc{File: h.File, Line: h.Line}
		c.Near = inCallerSubtree(h.File, callerRel)
		c.Trivial = likelyTrivial(name, h.File)
	}
	c.Macro = len(hits) == 0 || allDefine
	c.NonCallable = allNonCallable
	c.Follow = !c.Macro && !c.NonCallable && !c.Trivial && !c.NotVisible
	return c
}

// ownStatic は hits のうち、callerRel にある static の関数の定義の番号を返す。無ければ -1。
func ownStatic(e *Engine, hits []Def, callerRel string) int {
	for i, h := range hits {
		if h.Kind != "func" {
			continue
		}
		abs := e.Abs(h.File)
		if exactFile(e.Rel(abs), callerRel) && isStaticDef(abs, h.Line) {
			return i
		}
	}
	// 取り込みで同じ翻訳単位になるファイルの static（unit.go）
	for i, h := range hits {
		if h.Kind != "func" {
			continue
		}
		abs := e.Abs(h.File)
		if rel := e.Rel(abs); !isHeader(rel) && e.sameUnit(rel, callerRel) && isStaticDef(abs, h.Line) {
			return i
		}
	}
	return -1
}

// visibleAlt は hits のうち skip 以外で、callerRel から見える関数の定義の一番近いものの
// 番号を返す。無ければ -1。
func (e *Engine) visibleAlt(ctx context.Context, hits []Def, skip int, callerRel string) int {
	alt, score := -1, 0
	for i, h := range hits {
		if i == skip || h.Kind != "func" {
			continue
		}
		if vis, _ := e.defVisible(ctx, h.File, h.Line, callerRel); vis == visNo {
			continue
		}
		if s := rankDef(h.Kind, h.File, callerRel); alt < 0 || s > score {
			alt, score = i, s
		}
	}
	return alt
}

// expandCallee は1件の呼び出し先から更に下へ辿る。
func (e *Engine) expandCallee(ctx context.Context, c *Callee, maxDepth, cur int, visited map[string]bool, o CalleesOptions) {
	switch {
	case cur >= maxDepth:
		c.Stop = "depth"
		return
	case c.Macro || c.NonCallable:
		c.Stop = "not_a_function"
		return
	case c.Trivial:
		c.Stop = "trivial"
		return
	case c.Def == nil:
		c.Stop = "no_definition"
		return
	case c.NotVisible:
		// 呼び出しから見えない定義の中を、呼び出し先として並べない
		c.Stop = "not_visible"
		return
	}
	key := c.Name + "@" + c.Def.File
	if visited[key] {
		c.Stop = "visited"
		return
	}
	visited[key] = true
	sub, _, _, err := e.calleeLevel(ctx, e.Abs(c.Def.File), c.Def.Line, 0, c.Name, o, nil, false)
	if err != nil {
		c.Stop = "unreadable"
		return
	}
	c.Children = sub.direct
	c.Indirect = sub.indirect
	for i := range c.Children {
		e.expandCallee(ctx, &c.Children[i], maxDepth, cur+1, visited, o)
	}
}

func (e *Engine) attachPreviews(cs []Callee, n int) {
	for i := range cs {
		c := &cs[i]
		if c.Follow && c.Kind == "func" && c.Def != nil {
			if body, _, _, err := search.ExtractFuncBody(e.Abs(c.Def.File), c.Def.Line); err == nil {
				lines := strings.Split(body, "\n")
				if len(lines) > n {
					lines = lines[:n]
				}
				c.Preview = strings.Join(lines, "\n")
			}
		}
		if len(c.Children) > 0 {
			e.attachPreviews(c.Children, n)
		}
	}
}

// ---- path ----

const (
	pathDefaultDepth = 4
	pathMaxDepth     = 10 // --depth で指せる深さの上限
	// pathDeepDepth は関数ポインタも辿る探索の深さ。訪れる数と時間の上限の中で、--depth
	// より深くても探す（postgres の exec_simple_query から ExecSeqScan までは 8 段）
	pathDeepDepth    = 10
	pathCallerFanout = 60 // 1関数あたりに辿る呼び出し元の上限
	pathCalleeFanout = 40 // 同、呼び出し先（マクロと汎用品は数えない）
	pathVisitBudget  = 400
	pathTimeBudget   = 20 * time.Second // 1照会に数百 ms かかるので、数の上限だけでは待たされ過ぎる
)

// Step は経路の1段。File と CallLine は「次の関数を呼んでいる位置」。
type Step struct {
	Func     string `json:"func"`
	File     string `json:"file,omitempty"`
	CallLine int    `json:"call_line,omitempty"`
	Text     string `json:"text,omitempty"`
	Cond     *Cond  `json:"cond,omitempty"` // 呼び出しの行を囲む #if
	// Via は、次の関数を関数ポインタを通して呼んでいること（".read" はメンバー、
	// "fp" は関数の中のポインタ）。その行き先は、入れている所から引いたもの
	Via string `json:"via,omitempty"`
	// Confidence はこの段（この関数から次の関数へ）の確かさ。Why は high でない理由
	Confidence string `json:"confidence,omitempty"`
	Why        string `json:"why,omitempty"`
	// untyped は、関数ポインタのメンバーを型を確かめずに名前だけでつないだ段（rankPath が見る）
	untyped bool
}

type PathResult struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Found bool   `json:"found"`
	Path  []Step `json:"path"`
	// Confidence は経路の確かさ（一番弱い段のもの）。Weakest はその段の番号（1 始まり）
	Confidence string `json:"confidence,omitempty"`
	Weakest    int    `json:"weakest,omitempty"`
	Hops       int    `json:"hops"`
	Visited    int    `json:"visited"`
	Truncated  bool   `json:"truncated,omitempty"`
	// ViaPointers は、直接の呼び出しだけでは届かず、関数ポインタ（メンバー、ローカル、
	// 引数に入れている関数）を辿って見つけた経路であること
	ViaPointers bool `json:"via_pointers,omitempty"`
	// Boundaries は、経路が見つからなかったとき、静的に辿れる呼び出しが関数ポインタで
	// 途切れた所（そこから先は targets で行き先を引く）
	Boundaries []Boundary `json:"boundaries,omitempty"`
	// Stops は、経路が見つからないか関数ポインタを通る経路だけのとき、探索が先へ進めなかった
	// 呼び出し（ツリーの外の関数、外のマクロ、## で名前を作るマクロ、外の関数に渡した関数）。
	// 種類ごとに数の多い順で pathStopsShown 件まで。StopTotals は種類ごとの、名前の数の合計
	Stops      []PathStop     `json:"stops,omitempty"`
	StopTotals map[string]int `json:"stop_totals,omitempty"`
	// CompiledOut はビルドの設定で切れているとして辿らなかった呼び出しの数
	CompiledOut int `json:"compiled_out,omitempty"`
	// 探索の広さ。Visited は展開した関数の数（直接の呼び出しだけの探索と、関数ポインタも辿る
	// 探索の合計）、DepthDown / DepthUp は FROM から下へ、TO から上へ展開した段の数（深い方の探索）、
	// StoppedBy は探索を止めた上限（"visits"、"time"。辿り尽くしたか深さで止めたなら空）
	DepthDown int    `json:"depth_down"`
	DepthUp   int    `json:"depth_up"`
	Elapsed   string `json:"elapsed,omitempty"`
	StoppedBy string `json:"stopped_by,omitempty"`
	// PointerSearch は関数ポインタも辿る探索をしたこと。DirectDepth は直接の呼び出しだけの
	// 探索の深さ、DirectTruncated はその探索が上限や枠で切れたこと（直接の経路が無いとは言えない）
	PointerSearch   bool   `json:"pointer_search,omitempty"`
	DirectDepth     int    `json:"direct_depth,omitempty"`
	DirectTruncated bool   `json:"direct_truncated,omitempty"`
	Hint            string `json:"hint,omitempty"`
	// exhausted は探索が片側を辿り尽くして止めたこと（深さを上げても見つからない）
	exhausted bool
}

// Boundary は関数ポインタを通す呼び出し1つ（静的な経路が途切れる所）。
type Boundary struct {
	Func   string `json:"func"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Member string `json:"member"`
	Text   string `json:"text,omitempty"`
	// Local は、メンバーではなく関数の中のポインタ（引数、ローカル変数）Member を呼んでいること
	Local bool `json:"local,omitempty"`
}

// PathStop は、探索が先へ進めなかった呼び出しの名前 1 つ（Count は見た行の数）。File:Line は最初に見た行。
type PathStop struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Passed は Kind が callback のとき、Name に引数として渡している関数
	Passed string `json:"passed,omitempty"`
	Count  int    `json:"count"`
	Func   string `json:"func"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Text   string `json:"text,omitempty"`
}

// PathStop.Kind の値。
const (
	StopCallback     = "callback"      // ツリーの外の関数に、ツリーの中の関数を渡している
	StopOutside      = "outside"       // ツリーに定義の無い関数
	StopOutsideMacro = "outside_macro" // ツリーに定義の無い、大文字の名前（外のマクロだろう）
	StopPasted       = "pasted"        // 本体で ## を使って名前を組み立てるマクロ
)

// pathStopsShown は Stops に種類ごとに入れる名前の数。
const pathStopsShown = 5

type pathEdge struct {
	peer     string
	file     string
	callLine int
	text     string
	peerFile string // peer の定義のファイル（分かれば）
	via      string // 関数ポインタを通す呼び出しなら、その名前（".read"、"fp"）
	untyped  bool   // メンバーの持ち主の型を確かめずに、名前だけでつないだ
	// overflow は、呼び出し先の枠（pathCalleeFanout）の外の段。もう片側と出会うかは見るが、
	// その先へは展開しない
	overflow bool
}

const (
	pathPointerLookups = 16 // 関数ポインタの行き先を引く回数の上限（1 回が重い）
	pathPointerFanout  = 8  // 1 つの呼び出しから辿る行き先の上限
	pathBoundaryMax    = 10
	pathPointerFront   = 40 // 関数ポインタも辿るとき、1 段で下へ展開する関数の数
)

// Path は from から to へ届く呼び出しの経路を1本だけ返す。
//
// まず直接の呼び出しだけで探し、見つからなければ関数ポインタ（構造体のメンバー、
// 関数の中のポインタ）に入れている関数も辿って探し直す。それでも無ければ、関数
// ポインタを通す呼び出しのうち、行き先を引けずに途切れた所を返す。
//
// ビルドの設定があれば、設定で切れている呼び出しは段に使わない。
func (e *Engine) Path(ctx context.Context, from, to string, maxDepth int, dir string) (PathResult, error) {
	// 取り込みの閉包の印は、この問い合わせの中では 1 回だけ確かめる（visibility.go）
	ctx = withVisScope(ctx)
	// 索引のどこにも出てこない端（綴りの誤り）は、探す前に答える。探してから言うと、
	// 届かなかった呼び出しの一覧の後ろに埋もれる
	if r, ok := e.pathAbsentEnds(ctx, from, to); ok {
		return r, nil
	}
	res, err := e.pathAvoiding(ctx, from, to, maxDepth, dir, nil)
	if err == nil && !res.Found {
		if u := e.unknownEnds(ctx, from, to); u != "" {
			res.Hint = joinWhy(u, res.Hint)
		}
	}
	if maxDepth > pathMaxDepth {
		res.Hint = joinNote(res.Hint, pathDepthCapped(maxDepth))
	}
	// 直接の呼び出しだけで見つけた長い経路は、関数ポインタを通るもっと普通の経路（引数で
	// 受けた関数、表のメンバー）を探していない。1 本だけを「その仕組み」と読ませない
	switch {
	case err != nil || !res.Found || res.Hops < pathLongHops:
	case !res.PointerSearch:
		res.Hint = joinNote(res.Hint, "this is the shortest chain of direct calls; routes through function pointers were not tried because a direct one was found, and the usual route may be one of those: `--all` lists other routes, and `path` on a middle function narrows it")
	default:
		res.Hint = joinNote(res.Hint, "this is one of the shortest chains (the one with the fewest pointer hops); a rarer branch (a recheck or error path) can win a tie, so read its call lines: `--all` lists other routes, and `path` on a middle function narrows it")
	}
	return res, err
}

// pathAbsentEnds は、経路の端のどちらかが索引のどこにも出てこないとき、探さずに返す答え。
func (e *Engine) pathAbsentEnds(ctx context.Context, from, to string) (PathResult, bool) {
	fromName, _ := splitQualified(from)
	toName, _ := splitQualified(to)
	res := PathResult{From: fromName, To: toName, Path: []Step{}}
	var hs []string
	seen := map[string]bool{}
	for _, n := range []string{fromName, toName} {
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if e.absentName(ctx, n) {
			hs = append(hs, e.unknownNameHint(n, "symbol", nil))
		}
	}
	if len(hs) == 0 {
		return res, false
	}
	res.Hint = strings.Join(hs, "; ") + "; nothing was searched"
	return res, true
}

// pathLongHops は、直接の呼び出しだけの経路を「長い」とみて、ほかの経路もあり得ると言い添える段の数。
const pathLongHops = 6

// pathDepthCapped は --depth が上限を超えたときの言い添え（黙って浅くしない）。
func pathDepthCapped(asked int) string {
	return "--depth " + strconv.Itoa(asked) + " is above the limit; direct calls were searched to " + strconv.Itoa(pathMaxDepth) + " hops at most"
}

// unknownEnds は経路の両端のうち、索引に定義の無い名前を述べる（無ければ ""）。
// 綴りの誤りを「経路が無い」と読ませないため。
func (e *Engine) unknownEnds(ctx context.Context, names ...string) string {
	var hs []string
	for _, n := range names {
		name, _ := splitQualified(n)
		if h := e.unknownSymbol(ctx, name); h != "" {
			hs = append(hs, h)
		}
	}
	return strings.Join(hs, "; ")
}

// pathAvoiding は Path と同じ探索を、avoid の関数を通らずに行う（PathAll が 2 本目以降を探す）。
// ビルドの設定があれば、設定で切れている呼び出しは段に使わない。
func (e *Engine) pathAvoiding(ctx context.Context, from, to string, maxDepth int, dir string, avoid map[string]bool) (PathResult, error) {
	ctx = e.withOnlyBuilt(ctx)
	res, err := e.path(ctx, from, to, maxDepth, dir, avoid)
	if n := droppedBuilt(ctx); n > 0 {
		res.CompiledOut = n
		if !res.Found {
			h := strconv.Itoa(n) + " call(s) compiled out by the profile were not followed"
			if res.Hint != "" {
				h = res.Hint + "; " + h
			}
			res.Hint = h
		}
	}
	return res, err
}

func (e *Engine) path(ctx context.Context, from, to string, maxDepth int, dir string, avoid map[string]bool) (PathResult, error) {
	t0 := time.Now()
	done := func(r PathResult) PathResult {
		r.Elapsed = time.Since(t0).Round(100 * time.Millisecond).String()
		return r
	}
	// 2 回の探索はそれぞれ 20 秒まで。合わせても 30 秒で止める（2 回目が新しく 20 秒を
	// 使うと、1 つの問いに 40 秒かかる）
	ctx, cancel := context.WithTimeout(ctx, pathTimeBudget*3/2)
	defer cancel()
	if maxDepth <= 0 {
		maxDepth = pathDefaultDepth
	}
	// 始まりの関数の定義が無ければ、下へは 1 段も読めない。「全部探した」とは言わない
	if r, ok := e.pathNoStart(ctx, from, to, dir); ok {
		return done(r), nil
	}
	ps := newPathState()
	ps.shareCaches(ctx)
	ps.avoid = avoid
	res, err := e.pathSearch(ctx, ps, from, to, maxDepth, dir, false)
	res.DirectDepth = clamp(maxDepth, 1, pathMaxDepth)
	if err != nil || res.Found || ctx.Err() != nil {
		if ctx.Err() != nil && res.StoppedBy == "" && !res.Found {
			res.StoppedBy, res.Truncated = "time", true
		}
		return done(res), err
	}
	// 直接の呼び出しだけでは見つからなかった。関数ポインタを通す呼び出しは上（呼び出し元の側）
	// からは辿れないので、下からの展開に段を使えるよう深く探す（訪れる数と時間の上限は同じ）
	again, err := e.pathSearch(ctx, ps, from, to, max(maxDepth+2, pathDeepDepth), dir, true)
	if err != nil {
		return done(res), err
	}
	// 2 回の探索の広さを合わせる
	merge := func(r *PathResult) {
		r.Visited = res.Visited + again.Visited
		r.DepthDown, r.DepthUp = max(res.DepthDown, again.DepthDown), max(res.DepthUp, again.DepthUp)
		r.StoppedBy = cmp.Or(again.StoppedBy, res.StoppedBy)
		r.PointerSearch = true
		r.DirectDepth = res.DirectDepth
		r.DirectTruncated = res.Truncated
	}
	if again.Found {
		merge(&again)
		// 2 回目は深さも 2 段深く探すので、ポインタを使わない長い経路が見つかることもある
		for _, st := range again.Path {
			if st.Via != "" {
				again.ViaPointers = true
			}
		}
		if !again.ViaPointers && again.Hops > maxDepth {
			again.Hint = "this chain is longer than --depth " + strconv.Itoa(maxDepth) + " (it was found by searching deeper)"
		}
		if again.ViaPointers {
			// 関数ポインタを通る経路だけが見つかった。直接の経路が途切れた所も言う
			again.Boundaries = ps.bounds
			again.Stops, again.StopTotals = ps.stopList()
		}
		return done(again), nil
	}
	merge(&res)
	res.Truncated = res.Truncated || again.Truncated
	// 深さを上げて変わるのは、どちらかの探索が辿り尽くさずに深さで止まったとき
	res.exhausted = res.exhausted && again.exhausted
	// 途切れた所は、2 回目に行き先を引けなかった呼び出し。1 回目に途切れた所でも、2 回目に
	// 越えたもの（行き先を引けたもの）は言わない
	res.Boundaries = ps.bounds
	res.Stops, res.StopTotals = ps.stopList()
	res.Hint = pathMissHint(res, again.Hint)
	return done(res), nil
}

// pathNoStart は、始まりの関数 from の定義がツリーに（--dir の中に）無いときの答えを返す。
// 定義が無ければ、from が呼んでいるものは読めないので、探索はしない。
func (e *Engine) pathNoStart(ctx context.Context, from, to, dir string) (PathResult, bool) {
	if from == "" || to == "" {
		return PathResult{}, false
	}
	fromName, fromFile := splitQualified(from)
	toName, _ := splitQualified(to)
	if _, ok := e.pathDef(ctx, fromName, fromFile, dir); ok {
		return PathResult{}, false
	}
	res := PathResult{From: fromName, To: toName, Path: []Step{}}
	next := "; to see what reaches " + toName + " instead, run `callers " + toName + " --depth 3`"
	if dir != "" {
		if _, ok := e.pathDef(ctx, fromName, fromFile, ""); ok {
			res.Hint = fromName + " is defined outside --dir " + dir + ", so nothing was searched; drop --dir or widen it" + next
			return res, true
		}
	}
	res.Hint = fromName + " has no definition in the index (it is outside the indexed source, made by a macro the index does not read, or the index is old), so the calls it makes cannot be read and nothing was searched" + next
	return res, true
}

// pathMissHint は経路が見つからなかったときの言い添え。deep は関数ポインタも辿る探索の言い添え。
// 先へ進めなかった所があれば「全部探した」とは言わず、次に打つ問いを付ける。
func pathMissHint(res PathResult, deep string) string {
	to := res.To
	// 探索が辿り尽くさずに深さで止まったなら、深さを上げるのが最初の手（SQL の入口から
	// 記憶域までは 8 段以上ある）
	raise := ""
	if !res.exhausted && res.DirectDepth > 0 && res.DirectDepth < pathMaxDepth {
		raise = "the search stopped at the depth (--depth " + strconv.Itoa(res.DirectDepth) + "): raise --depth (up to " + strconv.Itoa(pathMaxDepth) + ") if the two are far apart; "
	}
	switch {
	case res.StoppedBy != "":
		return "the search stopped at its " + res.StoppedBy + " budget before exhausting the graph, so a path may still exist; scope it with --dir, or raise --depth if the two are far apart"
	case len(res.Boundaries) > 0:
		return raise + "no call chain within the depth through the calls it could follow, even through the function pointers it could resolve; it could not see past the function-pointer calls listed above; next: run `targets FILE:LINE` on one of them, or `callers " + to + " --depth 3` to search from the other end"
	}
	h := deep
	if raise != "" {
		h = raise + h
	}
	if n := res.StopTotals[StopCallback]; n > 0 {
		h += "; " + strconv.Itoa(n) + " function(s) passed to functions outside the tree were followed as low-certainty hops (the outside function may never call them)"
	}
	if n := res.StopTotals[StopOutside] + res.StopTotals[StopOutsideMacro]; n > 0 {
		h += "; calls to " + strconv.Itoa(n) + " name(s) not defined in the tree were not followed (listed above); next: `callers " + to + " --depth 3` to search from the other end"
	}
	return strings.TrimPrefix(h, "; ")
}

// stopList は先へ進めなかった呼び出しを、種類ごとに数の多い順（同じなら名前の順）に
// pathStopsShown 件まで並べ、種類ごとの名前の数を返す。
func (ps *pathState) stopList() ([]PathStop, map[string]int) {
	if len(ps.stops) == 0 {
		return nil, nil
	}
	byKind := map[string][]PathStop{}
	for _, st := range ps.stops {
		byKind[st.Kind] = append(byKind[st.Kind], *st)
	}
	totals := map[string]int{}
	var out []PathStop
	for _, k := range []string{StopCallback, StopOutside, StopOutsideMacro, StopPasted} {
		list := byKind[k]
		totals[k] = len(list)
		if len(list) == 0 {
			delete(totals, k)
			continue
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Count != list[j].Count {
				return list[i].Count > list[j].Count
			}
			if list[i].Name != list[j].Name {
				return list[i].Name < list[j].Name
			}
			return list[i].Passed < list[j].Passed
		})
		if len(list) > pathStopsShown {
			list = list[:pathStopsShown]
		}
		out = append(out, list...)
	}
	return out, totals
}

// Path は from から to へ届く呼び出しの経路を1本だけ返す。
//
// 深さ付きの callers / callees は部分木を丸ごと返すので、1本知りたいだけでも
// 数百件を読むことになる。両端から同時に探し（from からは呼び出し先、to からは
// 呼び出し元）、毎回小さい方の前線を伸ばして真ん中で出会わせる。よく呼ばれる
// 関数を to にしても、分岐の数は積ではなく和で済む。
func (e *Engine) pathSearch(ctx context.Context, ps *pathState, from, to string, maxDepth int, dir string, withPtr bool) (PathResult, error) {
	res := PathResult{From: from, To: to, Path: []Step{}}
	pm := newPathMeet()
	viaPtr := map[string]bool{} // 関数ポインタを通して見つけた関数
	if from == "" || to == "" {
		return res, errors.New("pass two function names: path FROM TO (for the layout of a directory use `structure`)")
	}
	if maxDepth <= 0 {
		maxDepth = pathDefaultDepth
	}
	limit := pathMaxDepth
	if withPtr {
		limit = max(pathMaxDepth+2, pathDeepDepth)
	}
	maxDepth = clamp(maxDepth, 1, limit)
	// 端は `name@file` でも指せる。たどった関数ごとに定義のファイルを持ち回り、
	// 同じ名前の別のファイルの static を経路に混ぜない
	fromName, fromFile := splitQualified(from)
	toName, toFile := splitQualified(to)
	res.From, res.To = fromName, toName
	if withPtr {
		e.goalMembers(ctx, pm, toName, toName+"@"+toFile, dir)
	}
	// 前線と控えは `名前@定義のファイル` で持つ（ファイルが分からなければ `名前@`）。名前だけで
	// 持つと、別のファイルの同じ名前の static を見た後で、本物の段を「もう見た」と捨てる
	compatible := func(a, b string) bool { return a == "" || b == "" || sameFile(a, b) }
	keyOf := func(name, file string) string { return name + "@" + file }
	fromKey, toKey := keyOf(fromName, fromFile), keyOf(toName, toFile)
	// 同じ関数どうし（path F F）は再帰の問い。始まりのキーに印を付けて終わりと分け、
	// 1 段以上で F に戻る経路を探す（印が無いと、始まりを「もう見た」として 0 段で終わる）
	selfLoop := fromName == toName && compatible(fromFile, toFile)
	if selfLoop {
		fromKey += selfLoopMark
	}
	unmark := func(k string) string { return strings.TrimSuffix(k, selfLoopMark) }
	down := map[string]pathEdge{} // 呼ばれる側 → 呼ぶ側
	up := map[string]pathEdge{}   // 呼ぶ側 → 呼ばれる側
	seenDown := map[string]bool{fromKey: true}
	seenUp := map[string]bool{toKey: true}
	downBy := map[string][]string{fromName: {fromKey}} // 名前 → 下から見つけたキー
	upBy := map[string][]string{toName: {toKey}}
	// meet は name の、file にある定義を、もう片側から見つけていればそのキーを返す
	meet := func(by map[string][]string, name, file string) (string, bool) {
		for _, k := range by[name] {
			if _, f := splitQualified(unmark(k)); compatible(f, file) {
				return k, true
			}
		}
		return "", false
	}
	deadline := time.Now().Add(pathTimeBudget)
	budgetLeft := func() bool { return res.Visited < pathVisitBudget && time.Now().Before(deadline) && ctx.Err() == nil }
	// outOfBudget は上限で止めたことを res に書く（どの上限か）
	outOfBudget := func() {
		res.Truncated = true
		if res.StoppedBy == "" {
			res.StoppedBy = "time"
			if res.Visited >= pathVisitBudget {
				res.StoppedBy = "visits"
			}
		}
	}

	// 両側とも段ごとに前線を持つ（cur は今の段の残り、next は次の段）。展開し終えた段の数の
	// 和が maxDepth に届くまで伸ばす。関数ポインタも辿るときは、1 回に展開するのは前線の
	// pathPointerFront 個までにし（関数ポインタの行き先で前線が大きくなる）、どちらを伸ばすかは
	// それまでの重さ（展開した関数の数。上の 1 つは pathUpCost と数える）の少ない側にする。上の
	// 1 段（呼び出し元を引く）は下の 1 段より重いので、数で比べると片側ばかり伸ばして段を使い切る。
	// 重さを時間で量ると、同じ問いでも回ごとに伸ばす側が変わり、答えの経路が変わる
	curDown, curUp := []string{fromKey}, []string{toKey}
	var nextDown, nextUp []string
	levelDown, levelUp := 0, 0
	downDoneAt := -1   // 下を辿り尽くしたときの、上の段の数
	exhausted := false // 片側を辿り尽くして止めた
	var spentDown, spentUp int
	// promote は今の段を展開し終えた側の、次の段を今の段にする
	promoteDown := func() {
		if len(curDown) > 0 {
			return
		}
		// 直接の呼び出しで見つけた関数を先に展開する。関数ポインタの行き先は数が多く、
		// それぞれの展開がまた重い問い合わせになるので、後に回す
		sort.SliceStable(nextDown, func(i, j int) bool { return !viaPtr[nextDown[i]] && viaPtr[nextDown[j]] })
		curDown, nextDown = nextDown, nil
		levelDown++
	}
	promoteUp := func() {
		if len(curUp) > 0 {
			return
		}
		curUp, nextUp = nextUp, nil
		levelUp++
	}
	take := func(cur *[]string) []string {
		batch := *cur
		if withPtr && len(batch) > pathPointerFront {
			batch = batch[:pathPointerFront]
		}
		*cur = (*cur)[len(batch):]
		return batch
	}
	// 出会った経路は、展開している前線の分を最後まで見てから 1 本選ぶ（found）。最初に出会った
	// ものをすぐ返すと、同じ長さで関数ポインタを通らない経路があっても、前線の並びで先に出会った
	// 方になる
	// 1 本見つけた後の残りは、関数ポインタの行き先を引かずに見る（引く問い合わせは重く、
	// 見つかっても関数ポインタの段が増えるだけで、選ばれない）
	var found []PathResult
	best := func(dd, du int) PathResult {
		pick := 0
		for i := 1; i < len(found); i++ {
			a, b := found[i], found[pick]
			if a.Hops != b.Hops {
				if a.Hops < b.Hops {
					pick = i
				}
				continue
			}
			if pointerHops(a) < pointerHops(b) {
				pick = i
			}
		}
		res.DepthDown, res.DepthUp = dd, du
		r := found[pick]
		r.Visited, r.Truncated, r.StoppedBy = res.Visited, res.Truncated, res.StoppedBy
		r.DepthDown, r.DepthUp = res.DepthDown, res.DepthUp
		return e.rankPath(ctx, e.notePath(ctx, r))
	}
	// meetsUp は、下から見つけた name（file にある定義）が、上から見つけた関数か
	meetsUp := func(name, file string) bool {
		_, ok := meet(upBy, name, file)
		return ok
	}

	for levelDown+levelUp < maxDepth {
		// 直接の呼び出しだけなら、片側を辿り尽くした時点で、もう片側を伸ばしても出会わない
		// （from から届く関数を全部見た、または to を呼ぶ関数を全部見た）。関数ポインタも
		// 辿るときは、上だけが見る段（関数を値として入れた所）がある。それでも下を辿り尽くした
		// 後に出会えるのは、下で見つけた関数が値として入れた関数の所だけなので、上はあと 1 段で
		// やめる（届かない 2 つの間で、時間の上限まで上を広げない）
		if withPtr {
			if len(curDown) == 0 && downDoneAt < 0 {
				downDoneAt = levelUp
			}
			if len(curUp) == 0 && len(curDown) == 0 || downDoneAt >= 0 && levelUp > downDoneAt {
				exhausted = true
				break
			}
		} else if len(curDown) == 0 || len(curUp) == 0 {
			exhausted = true
			break
		}
		if !budgetLeft() {
			outOfBudget()
			break
		}
		var goDown bool
		switch {
		case len(curUp) == 0:
			goDown = true
		case len(curDown) == 0:
			goDown = false
		case withPtr:
			goDown = spentDown <= spentUp
		default:
			goDown = len(curDown) <= len(curUp)
		}
		if goDown {
			batch := take(&curDown)
			if withPtr {
				plain := make([]string, len(batch))
				for i, k := range batch {
					plain[i] = unmark(k)
				}
				e.prefetchStores(ctx, ps, plain, dir)
			}
			for _, key := range batch {
				if !budgetLeft() {
					outOfBudget()
					break
				}
				res.Visited++
				spentDown++
				name, file := splitQualified(unmark(key))
				eds := e.pathExpandDown(ctx, ps, pm, name, file, dir, toName, &res.Truncated, withPtr && len(found) == 0, meetsUp)
				for _, ed := range eds {
					if e.onlyBuilt(ctx) && e.compiledOut(ctx, ed.file, ed.callLine) {
						countDropped(ctx, 1)
						continue
					}
					pk := keyOf(ed.peer, ed.peerFile)
					if seenDown[pk] || ps.avoid[ed.peer] {
						continue
					}
					seenDown[pk] = true
					downBy[ed.peer] = append(downBy[ed.peer], pk)
					down[pk] = pathEdge{peer: key, file: ed.file, callLine: ed.callLine, text: ed.text, via: ed.via, untyped: ed.untyped}
					if uk, ok := meet(upBy, ed.peer, ed.peerFile); ok {
						found = append(found, joinPath(res, fromKey, toKey, pk, uk, down, up))
						continue
					}
					if ed.overflow {
						continue // 控えには入れた。枠の外なので下へは展開しない
					}
					nextDown = append(nextDown, pk)
					if ed.via != "" {
						viaPtr[pk] = true
					}
				}
			}
			if len(found) > 0 {
				return best(levelDown+1, levelUp), nil
			}
			promoteDown()
			continue
		}
		// 呼び出し元は 1 つ引くのに数百 ms かかるので、前線の分をまとめて並列に引く
		batch := take(&curUp)
		fs := make([]ImpactFunc, len(batch))
		for i, key := range batch {
			fs[i].Func, fs[i].File = splitQualified(key)
		}
		looked := e.pathCallerSites(ctx, ps, fs, dir)
		for i, key := range batch {
			res.Visited++
			spentUp += pathUpCost
			name := fs[i].Func
			sites, truncated, err := looked[i].sites, looked[i].truncated, looked[i].err
			if err != nil {
				continue // 1関数の失敗で探索全体を止めない
			}
			if truncated {
				res.Truncated = true
			}
			// 呼び出し元の候補と、そこへの段の印（関数ポインタを通すなら空でない）
			type upCand struct {
				site search.CallSite
				via  string
			}
			var cands []upCand
			for si, s := range sites {
				// `s->method->ssl3_enc->mac(...)` の ssl3_enc はメンバーで、同じ名前の関数ではない
				if s.Indirect && !s.Table && onlyAsMember(s.Text, name) {
					continue
				}
				// 関数ポインタのメンバーに入れている所なら、入れている表や関数ではなく、
				// そのメンバーを通して呼んでいる所（型が合うもの）を呼び出し元にする。
				// メンバーも控え、下から同じメンバーを通す呼び出しに出会えばつなぐ。
				// 1 つごとに問い合わせが要るので、枠（pathCallerFanout）の中だけ
				if withPtr && len(found) == 0 && (s.Table || s.Indirect) && si < pathCallerFanout {
					if slots := e.siteStores(ctx, s, name); len(slots) > 0 {
						for _, sl := range slots {
							dc, typeUnknown, ok := pm.addStore(sl.Member, sl.Struct, key)
							if ok && !seenDown[key] {
								down[key] = pathEdge{peer: dc.key, file: dc.file, callLine: dc.callLine, text: dc.text, via: "." + sl.Member, untyped: typeUnknown}
								found = append(found, joinPath(res, fromKey, toKey, key, key, down, up))
								delete(down, key)
								continue
							}
							table := ""
							if s.Table {
								table = s.Func
							}
							for _, ms := range e.dropCompiledOut(ctx, e.pathMemberCallers(ctx, ps, sl, table)) {
								cands = append(cands, upCand{site: ms, via: "." + sl.Member})
							}
						}
						continue
					}
				}
				// 表に入れている所と、関数を値として渡している所は呼び出しではない。
				// 直接の呼び出しだけで探すときは辿らず、関数ポインタも辿るときは印を付ける
				via := ""
				switch {
				case s.Table:
					via = "table " + s.Func
				case s.Indirect:
					via = "pointer"
				}
				if via != "" && !withPtr {
					continue
				}
				cands = append(cands, upCand{site: s, via: via})
			}
			// 前線に入れる（さらに上へ展開する）のは pathCallerFanout 件まで。それより後ろの
			// 呼び出し元も控えには入れ、下から見つけた関数と出会えばつなぐ（呼び出し元の多い
			// XLogInsert で、枠の外の AssignTransactionId を捨てると、3 段の経路を見落とす）
			added := 0
			for _, c := range cands {
				s := c.site
				// 呼び出し元の関数は、呼び出しのあるファイルで定義されている
				ck := keyOf(s.Func, e.Rel(s.File))
				if s.Func == "" || seenUp[ck] || ps.avoid[s.Func] {
					continue
				}
				seenUp[ck] = true
				upBy[s.Func] = append(upBy[s.Func], ck)
				up[ck] = pathEdge{peer: key, file: e.Rel(s.File), callLine: s.CallLine, text: strings.TrimSpace(s.Text), via: c.via}
				if dk, ok := meet(downBy, s.Func, e.Rel(s.File)); ok {
					found = append(found, joinPath(res, fromKey, toKey, dk, ck, down, up))
					continue
				}
				if added >= pathCallerFanout {
					// 控えには入れたので、後で下から出会えばつなぐ。上へは展開しない
					res.Truncated = true
					continue
				}
				added++
				nextUp = append(nextUp, ck)
			}
		}
		if len(found) > 0 {
			return best(levelDown, levelUp+1), nil
		}
		promoteUp()
	}
	res.Hops = maxDepth
	res.DepthDown, res.DepthUp = levelDown, levelUp
	res.exhausted = exhausted
	switch {
	case selfLoop && budgetLeft() && !res.Truncated:
		res.Hint = fromName + " does not reach itself through the calls it can read within the depth (no recursion seen); calls made by macros it cannot expand are not seen"
	case !budgetLeft():
		outOfBudget()
		res.Hint = "the search hit its budget before exhausting the graph, so a path may still exist; scope it with --dir, or raise --depth if the two are far apart"
	case exhausted && len(curDown) == 0:
		res.Hint = "every function " + fromName + " reaches through the calls it can read was searched, and " + toName + " is not among them"
		if res.Truncated {
			res.Hint += " (functions with many calls were followed only through their first " + strconv.Itoa(pathCalleeFanout) + ")"
		}
	case exhausted:
		res.Hint = "every function that calls " + toName + " was searched, and " + fromName + " is not among them"
		if res.Truncated {
			res.Hint += " (functions with many callers were followed only through their first " + strconv.Itoa(pathCallerFanout) + ")"
		}
	case res.Truncated:
		// 時間と数の上限には達していない。枠で一部だけ辿った関数があった
		res.Hint = "functions with many calls or callers were followed only through their first " + strconv.Itoa(pathCalleeFanout) + " calls and " + strconv.Itoa(pathCallerFanout) + " callers, so a path may still exist through the rest; scope it with --dir"
	default:
		res.Hint = "no direct call chain within the depth; calls through function pointers or macros are invisible to a text-based engine"
	}
	return res, nil
}

// pathUpCost は上へ 1 つ展開する（呼び出し元を引く）重さを、下へ 1 つ展開する重さで数えたもの。
// postgres で測ると、下は 1 つ 15 ms ほど、上は並列に引いても 1 つ 60 ms ほど。
const pathUpCost = 4

// pointerHops は経路のうち、関数ポインタ（と外の関数に渡した関数）を通る段の数。
func pointerHops(r PathResult) int {
	n := 0
	for _, s := range r.Path {
		if s.Via != "" {
			n++
		}
	}
	return n
}

// selfLoopMark は path F F で、始まりの F のキーに付ける印。
const selfLoopMark = "#from"

// joinPath は出会った所から両側を復元して from → to の一本道にする。
// joinPath は、下から見つけた meetDown と上から見つけた meetUp（同じ関数。片方はファイルが
// 分からないことがある）で両側の経路をつなぐ。キーは `名前@ファイル`。
func joinPath(res PathResult, fromKey, toKey, meetDown, meetUp string, down, up map[string]pathEdge) PathResult {
	var head []Step
	for cur := meetDown; cur != fromKey; {
		ed, ok := down[cur]
		if !ok {
			break
		}
		name, _ := splitQualified(ed.peer)
		head = append([]Step{{Func: name, File: ed.file, CallLine: ed.callLine, Text: ed.text, Via: ed.via, untyped: ed.untyped}}, head...)
		cur = ed.peer
	}
	var tail []Step
	for cur := meetUp; cur != toKey; {
		ed, ok := up[cur]
		if !ok {
			break
		}
		name, _ := splitQualified(cur)
		tail = append(tail, Step{Func: name, File: ed.file, CallLine: ed.callLine, Text: ed.text, Via: ed.via, untyped: ed.untyped})
		cur = ed.peer
	}
	res.Path = append(append(head, tail...), Step{Func: res.To})
	res.Found = true
	res.Hops = len(res.Path) - 1
	return res
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// writtenBy は、file の line 行から始まる関数 fn が、関数形のマクロ fn を呼んで書かれた
// もの（`DEFINE_RUN_ONCE_STATIC(ossl_init_base) {`）なら、マクロの最初の引数を返す。
func (e *Engine) writtenBy(ctx context.Context, fn, file string, line int) string {
	// 呼び出し元の 1 行ごとに引くので、名前ごとの答えを使い回す（索引を引くのは名前ごとに 1 回）
	g := e.derivedGen()
	isMacro, seen := e.funcMacros.Load(fn)
	if !seen {
		_, ok := funcLikeDefine(fn, e.indexDefs(ctx, fn))
		isMacro = e.storeDerived(&e.funcMacros, g, fn, ok)
	}
	if !isMacro.(bool) {
		return ""
	}
	lines, err := search.CachedLines(e.Abs(file))
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	t := strings.TrimSpace(lines[line-1])
	if !macroMade(fn, search.DefHit{Kind: "func", Text: t}) {
		return ""
	}
	arg := t[strings.Index(t, "(")+1:]
	if i := strings.IndexAny(arg, ",)"); i >= 0 {
		arg = arg[:i]
	}
	return strings.TrimSpace(arg)
}

// pruneCallees は設定で切れている呼び出し先を、その下の段ごと落とす。
func pruneCallees(ctx context.Context, cs []Callee) []Callee {
	out := cs[:0]
	for _, c := range cs {
		if c.Cond != nil && c.Cond.Built == "no" {
			countDropped(ctx, 1)
			continue
		}
		c.Children = pruneCallees(ctx, c.Children)
		out = append(out, c)
	}
	return out
}
