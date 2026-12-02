package engine

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 使われていない static 関数。static 関数は自分のファイルの中からしか呼べないので、
// そのファイルの中に、自分の本体とプロトタイプ宣言の外の出現が無ければ、使われていない
// （関数ポインタとして渡す、表に入れる、も出現として数えるので、それも無い）。
// 消し忘れのハンドラー、登録し忘れのコールバック、#if で外れた呼び出しの名残が見つかる。
// 外部リンケージの関数はツリー全体を見ないと言えないので扱わない。ヘッダーの static
// inline は取り込む側のためのものなので扱わない。

// UnusedFunc は使われていない static 関数1つ。
type UnusedFunc struct {
	Func string `json:"func"`
	File string `json:"file"`
	Line int    `json:"line"`
	// Marked は、作者が __maybe_unused と書いていること（使われないことがあると分かっている）
	Marked bool `json:"marked_maybe_unused,omitempty"`
	// Maybe は、文字には出ないが使われているかもしれない理由（## で名前を組み立てる
	// マクロがある、ツリーに無い .c を #include している）。空なら使われていない
	Maybe string `json:"maybe,omitempty"`
	// If は定義を囲む #if の条件（外側から。インクルードガードは除く）
	If []string `json:"if,omitempty"`
	// CompiledOut は、定義がコンパイルされないと分かるときの理由（#if 0、ツリーのどこでも
	// 定義されないフラグの #ifdef NOT_USED、ビルドの設定で偽）。使われていないのではなく、
	// そもそもコンパイルされない、という別の言い方になる
	CompiledOut string `json:"compiled_out,omitempty"`
}

type UnusedResult struct {
	Scope string       `json:"scope"`
	Files int          `json:"files"`
	Funcs []UnusedFunc `json:"funcs"`
	// Global は外部リンケージの関数を見た答え（unused --global）。Candidates は見た関数の数、
	// Excluded は文字に出なくても使われるとして外した数（理由ごと）
	Global     bool           `json:"global,omitempty"`
	Candidates int            `json:"candidates,omitempty"`
	Excluded   map[string]int `json:"excluded,omitempty"`
	Elapsed    string         `json:"elapsed,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
	Hint       string         `json:"hint,omitempty"`
}

const (
	unusedMaxFiles = 20000
	unusedBudget   = 60 * time.Second
)

// Unused は scope（ディレクトリかファイル。空ならツリー全体）の中の、使われていない
// static 関数を返す。
func (e *Engine) Unused(ctx context.Context, scope string) (UnusedResult, error) {
	return e.UnusedWith(ctx, scope, false)
}

// UnusedWith は global なら、static でない関数のうちツリーのどこからも使われていないものを返す
// （unusedglobal.go）。
func (e *Engine) UnusedWith(ctx context.Context, scope string, global bool) (UnusedResult, error) {
	res := UnusedResult{Funcs: []UnusedFunc{}}
	abs := e.Root
	if scope != "" {
		abs = e.Abs(scope)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return res, err
	}
	res.Scope = e.Rel(abs)
	var files []string
	if fi.IsDir() {
		_ = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			// リンク（Windows のジャンクションも）は辿らない。クローンしたリポジトリの中のリンクは
			// ツリーの外やネットワークの共有を指していることがあり、開くと資格情報を送ってしまう
			if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
				return nil
			}
			if d.IsDir() {
				if p != abs && strings.HasPrefix(d.Name(), ".") || search.IsExcludedDir(p) {
					return filepath.SkipDir
				}
				return nil
			}
			if isUnitFile(p) && !search.IsExcluded(p) {
				files = append(files, p)
			}
			if len(files) >= unusedMaxFiles {
				res.Truncated = true
				return filepath.SkipAll
			}
			return nil
		})
	} else if isUnitFile(abs) {
		files = []string{abs}
	} else {
		// ヘッダーの static inline は、取り込む全部のファイルで使われうるので数えない
		res.Hint = "unused reads source files (.c and C++ sources); a header's static inline functions are used wherever it is included"
	}
	if global {
		if err := e.unusedGlobal(ctx, &res, files); err != nil {
			return res, err
		}
		sortUnused(res.Funcs)
		switch {
		case res.Truncated:
			res.Hint = "stopped early (file count or time), so the list is partial; pass a smaller directory"
		default:
			res.Hint = "uses are read from the gtags reference index over the whole tree (prototypes and the function's own body do not count); calls from code outside the tree, from generated files or by name at run time (dlsym) are not seen"
		}
		return res, nil
	}
	deadline := time.Now().Add(unusedBudget)
	// ツリー全体の検索（## のマクロ、取り込まれる .c）は、ファイルを読むのと同時に進める
	var includedSrc map[string]string
	pastes := e.startPasteScan(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		includedSrc = e.includedSources(ctx)
	}()
	// ファイルごとの答えは互いに依らないので、コアの数だけ並べて読む
	per := make([][]UnusedFunc, len(files))
	done := make([]bool, len(files))
	parallelEach(len(files), func(i int) bool {
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false
		}
		per[i] = e.unusedIn(files[i])
		done[i] = true
		return true
	})
	wg.Wait()
	for i, f := range files {
		if !done[i] {
			res.Truncated = true
			continue
		}
		res.Files++
		got := per[i]
		// ほかの .c に #include される .c（postgres の regc_*.c）の static は、取り込む側で使われる
		if by, ok := includedSrc[strings.ToLower(filepath.Base(f))]; ok {
			for i := range got {
				if got[i].Maybe == "" {
					got[i].Maybe = "this file is #included by " + by
				}
			}
		}
		res.Funcs = append(res.Funcs, got...)
	}
	e.markPastedNames(ctx, pastes, res.Funcs, true)
	e.markCompiledOut(ctx, res.Funcs)
	e.markUsedElsewhere(ctx, res.Funcs)
	sortUnused(res.Funcs)
	if res.Truncated {
		res.Hint = "stopped early (file count or time), so the list is partial; pass a smaller directory"
	}
	return res, nil
}

func sortUnused(fs []UnusedFunc) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].File != fs[j].File {
			return fs[i].File < fs[j].File
		}
		return fs[i].Line < fs[j].Line
	})
}

// unusedIn は1つのファイルの、使われていない static 関数。
//
// 関数ごとに全部の行を正規表現で見ると、関数の数 × 行の数になり、postgres の src で
// 1 分を超えた。ファイルを 1 回だけ語に分け、static 関数の名前ごとに出てくる行を控えて
// から、その行だけを確かめる。
func (e *Engine) unusedIn(abs string) []UnusedFunc {
	lines, err := search.CachedLines(abs)
	if err != nil {
		return nil
	}
	frs := search.CachedFunctionRanges(abs)
	type statFn struct {
		fr   search.FuncRange
		line int // 名前の行
	}
	var stats []statFn
	want := map[string]bool{}
	for _, fr := range frs {
		if fr.Table {
			continue
		}
		nl := signatureNameLine(lines, fr)
		if !isStaticIn(lines, nl) {
			continue
		}
		stats = append(stats, statFn{fr, nl})
		want[fr.Name] = true
	}
	if len(stats) == 0 {
		return nil
	}
	code := search.CodeLines(lines)
	// "..." で取り込むファイルのうち、このファイルの隣から見つかるもの（Linux の
	// tree.c が取り込む tree_nocb.h のように、static 関数を使う本体の一部を分けたもの）と、
	// .c などヘッダーでないもの（生成されるコードを取り込む形）の中身も、このファイルとして見る
	type included struct {
		code []string
		frs  []search.FuncRange
	}
	var extra []included
	missing := ""
	for _, l := range lines {
		if !strings.Contains(l, "include") {
			continue
		}
		m := reIncludeSrc.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		p := filepath.Join(filepath.Dir(abs), filepath.FromSlash(m[1]))
		if inc, err := search.CachedLines(p); err == nil {
			extra = append(extra, included{code: search.CodeLines(inc), frs: search.CachedFunctionRanges(p)})
		} else if !isHeader(m[1]) && missing == "" {
			missing = m[1]
		}
	}
	// 名前 → 出てくる行（1 始まり、昇順）。コメント・文字列・#if 0 の中の出現は数えない
	// （CodeLines が落としている）。ただし CodeLines は #define の行も空にするので、
	// マクロの本体の中の使用（`#define SH_ALLOCATE pagetable_allocate`）は元の行で見る
	occ := map[string][]int{}
	inDef := false
	for i, l := range lines {
		def := inDef || isDefineLine(l)
		inDef = def && strings.HasSuffix(strings.TrimRight(l, " \t\r"), "\\")
		text := code[i]
		if def {
			text = reLineComment.ReplaceAllString(reBlockComment.ReplaceAllString(l, " "), "")
		}
		eachIdent(text, func(w string, _ int) {
			if want[w] {
				if o := occ[w]; len(o) == 0 || o[len(o)-1] != i+1 {
					occ[w] = append(o, i+1)
				}
			}
		})
	}
	var out []UnusedFunc
	for _, sf := range stats {
		fr := sf.fr
		used := false
		var reProto *regexp.Regexp
		proto := func(s string) bool {
			if reProto == nil {
				reProto = regexp.MustCompile(`\b` + regexp.QuoteMeta(fr.Name) + `\s*\([^{]*\)\s*;\s*$`)
			}
			return reProto.MatchString(s)
		}
		for _, n := range occ[fr.Name] {
			// 自分の本体（再帰も使われている内に入らない）。#ifdef / #else で同じ名前の定義が
			// 2 つあるときは、もう片方の本体も
			if inSameNamed(frs, fr.Name, n) {
				continue
			}
			l := code[n-1]
			col := wordIndex(l, fr.Name)
			if col < 0 {
				// #define の中の使用
				used = true
				break
			}
			// 関数の外のプロトタイプ宣言は使っている内に入らない。名前の前に ( = , があれば
			// 宣言ではなく、マクロの引数などの中の使用（DEFINE_CLASS(x, T, unlock_timer(_T), ...);）
			// 引数が次の行に続くプロトタイプ（`static int f(int a,` / `int b);`）は ; まで読む
			// 同じ名前の構造体のタグ（`struct name x;`）やメンバーの名前は、関数の使用ではない
			if search.NotFunctionUse(l, fr.Name, !inFuncRanges(frs, n)) {
				continue
			}
			joined := l
			for k := n; k < len(code) && k < n+5 && !strings.ContainsAny(joined, ";{"); k++ {
				joined += " " + code[k]
			}
			if proto(joined) && !inFuncRanges(frs, n) && !strings.ContainsAny(l[:col], "(=,") {
				continue
			}
			used = true
			break
		}
		for _, inc := range extra {
			if used {
				break
			}
			for k, l := range inc.code {
				// 取り込むヘッダーのプロトタイプ（`static int helper(void);`）は使用ではない。
				// 関数の本体の中の `d = helper(v);` は呼び出し（取り込む .c の中の呼び出し）
				if strings.Contains(l, fr.Name) && wordIndex(l, fr.Name) >= 0 && (!proto(l) || inFuncRanges(inc.frs, k+1)) {
					used = true
					break
				}
			}
		}
		if used {
			continue
		}
		u := UnusedFunc{Func: fr.Name, File: e.Rel(abs), Line: sf.line}
		if strings.Contains(strings.Join(lines[fr.Start-1:sf.line], " "), "__maybe_unused") {
			u.Marked = true
		}
		if inStringLiteral(lines, fr.Name) {
			// 文字列の中だけに名前がある（`__attribute__((alias("foo")))`、asm の "call foo"）
			u.Maybe = "named inside a string (alias, asm or a lookup by name?)"
		}
		if u.Maybe == "" && missing != "" {
			u.Maybe = "the file includes " + missing + ", which is not in the tree (generated by the build?)"
		}
		out = append(out, u)
	}
	return out
}

// isDefineLine は #define の行（継続行の頭）か。
func isDefineLine(l string) bool {
	t := strings.TrimLeft(l, " \t")
	if !strings.HasPrefix(t, "#") {
		return false
	}
	t = strings.TrimLeft(t[1:], " \t")
	return strings.HasPrefix(t, "define") && len(t) > 6 && (t[6] == ' ' || t[6] == '\t')
}

// eachIdent は s の中の名前（C の識別子）を、位置と一緒に順に fn へ渡す。数の一部（0x1f の
// x1f）は名前ではない。
func eachIdent(s string, fn func(w string, at int)) {
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			for i < len(s) && isIdentChar(s[i]) {
				i++
			}
		case isIdentStart(c) && c != '$':
			j := i + 1
			for j < len(s) && isIdentChar(s[j]) {
				j++
			}
			fn(s[i:j], i)
			i = j
		default:
			i++
		}
	}
}

// inStringLiteral は lines の文字列の中に name が語として出てくるか（`"[^"]*\bname\b[^"]*"` の形）。
func inStringLiteral(lines []string, name string) bool {
	var re *regexp.Regexp
	for _, l := range lines {
		if !strings.Contains(l, name) || !strings.Contains(l, "\"") {
			continue
		}
		if re == nil {
			re = regexp.MustCompile(`"[^"]*\b` + regexp.QuoteMeta(name) + `\b[^"]*"`)
		}
		if re.MatchString(l) {
			return true
		}
	}
	return false
}

// inSameNamed は line 行が name という名前の関数の本体の中か。
func inSameNamed(frs []search.FuncRange, name string, line int) bool {
	for _, fr := range frs {
		if fr.Name == name && fr.Start <= line && line <= fr.End {
			return true
		}
	}
	return false
}

func inFuncRanges(frs []search.FuncRange, line int) bool {
	for _, fr := range frs {
		if fr.Start <= line && line <= fr.End {
			return true
		}
	}
	return false
}

// signatureNameLine は関数の範囲のうち、名前が書かれている行（前のコメントや戻り値の型の
// 行を含むことがあるので、名前の直後に ( がある最初の行）。
func signatureNameLine(lines []string, fr search.FuncRange) int {
	for i := fr.Start; i <= fr.End && i <= len(lines); i++ {
		l := lines[i-1]
		for off := 0; off < len(l); {
			k := wordIndex(l[off:], fr.Name)
			if k < 0 {
				break
			}
			rest := strings.TrimLeft(l[off+k+len(fr.Name):], " \t")
			if strings.HasPrefix(rest, "(") {
				return i
			}
			off += k + len(fr.Name)
		}
	}
	return fr.Start
}

var (
	reIncludeSrc = regexp.MustCompile(`^\s*#\s*include\s*"([^"]+)"`)
	// ## の後ろと前の断片。1 つの正規表現の選択肢にすると、`_name##_map_lookup_batch` で
	// 前の断片（_name##）が ## を使い切り、後ろの断片が取れない
	rePastedAfter  = regexp.MustCompile(`##\s*([A-Za-z_]\w+)`)
	rePastedBefore = regexp.MustCompile(`([A-Za-z_]\w+)\s*##`)
)

// pasteCand は、関数の名前を ## でつないで作るときの断片と、残りの部分（マクロの引数として
// 渡されるはずの名前）。
type pasteCand struct {
	frag string // 理由として見せる断片（両側なら `a" and "b`）
	rest string
}

// pasteCands は名前をマクロの断片とつないで作れる形を、前の断片・後ろの断片・両側の順に返す。
func pasteCands(name string, frags []string) []pasteCand {
	var pre, suf []string
	for _, f := range frags {
		if len(f) >= len(name) {
			continue
		}
		if strings.HasPrefix(name, f) {
			pre = append(pre, f)
		}
		if strings.HasSuffix(name, f) {
			suf = append(suf, f)
		}
	}
	var out []pasteCand
	for _, p := range pre {
		out = append(out, pasteCand{p, name[len(p):]})
	}
	for _, s := range suf {
		out = append(out, pasteCand{s, name[:len(name)-len(s)]})
	}
	for _, p := range pre {
		for _, s := range suf {
			if len(p)+len(s) < len(name) {
				out = append(out, pasteCand{p + "\" and \"" + s, name[len(p) : len(name)-len(s)]})
			}
		}
	}
	return out
}

// 残りの部分は数字だけのこともある（`raid6_rvv ## _n ## _gen_syndrome_real` に 1 を渡す）
var reIdentWord = regexp.MustCompile(`\w+`)

// argOccurrence は name が呼び出しの引数として書かれている形。
func argOccurrence(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[(,])\s*` + regexp.QuoteMeta(name) + `\s*(?:[,)]|\\?\s*$)`)
}

// markPasted は、断片とつないで名前を作れる関数に Maybe を付ける。断片で始まるか終わるだけ
// では足りない: マクロが名前を作るには、残りの部分（`__check_##name` で __check_foo なら
// foo）をどこかでマクロの引数として渡していなければならない。moduleparam.h の
// `__check_##name` があるだけで、__check_ で始まる関数が全部「たぶん使われている」になって
// いた。残りの部分は全部まとめて 1 回の検索で確かめる。
func (e *Engine) markPasted(ctx context.Context, fs []UnusedFunc, cands [][]pasteCand) {
	seen := map[string]bool{}
	var rests []string
	for _, cs := range cands {
		for _, c := range cs {
			if !seen[c.rest] {
				seen[c.rest] = true
				rests = append(rests, regexp.QuoteMeta(c.rest))
			}
		}
	}
	if len(rests) == 0 {
		return
	}
	// 引数としての出現: ( か , の後ろで、, か ) の前（複数行の引数なら行の頭か終わり）
	arg := `(?:^|[(,])\s*(` + strings.Join(rests, "|") + `)\s*(?:[,)]|\\?\s*$)`
	passed := map[string]bool{}
	ms, err := search.Search(ctx, search.Options{
		Pattern: arg, Dir: e.Root, Regex: true, CaseSensitive: true,
		FileGlob: sourceGlob, ContextLines: -1,
	})
	if err != nil {
		// 確かめられないなら、前と同じく断片だけで「たぶん」にする
		for k := range seen {
			passed[k] = true
		}
	} else {
		// 1 行に候補が並ぶ（`F(a, b)`）と、まとめた正規表現では , を前の一致が使い切るので、
		// 候補の名前ごとに確かめ直す
		for _, m := range ms {
			for _, id := range reIdentWord.FindAllString(m.Text, -1) {
				if seen[id] && !passed[id] && argOccurrence(id).MatchString(m.Text) {
					passed[id] = true
				}
			}
		}
	}
	for i, cs := range cands {
		for _, c := range cs {
			if passed[c.rest] {
				fs[i].Maybe = "a macro builds names with ## and \"" + c.frag + "\""
				break
			}
		}
	}
}

// pastedPart は ## でつなぐ断片を、名前の一部として数えるか。4 文字以上、または `_` と
// 英字を含む 3 文字（`op_`、`_fn`）。`__`、`_s`、`i_` のような断片は、どの名前の頭か
// 終わりにも合ってしまい、本当に使われていない関数まで「たぶん」にする
func pastedPart(f string) bool {
	letters := strings.Trim(f, "_0123456789")
	if letters == "" {
		return false
	}
	return len(f) >= 4 || (len(f) == 3 && strings.Contains(f, "_"))
}

// inDefine は line 行（1 始まり）が #define か、その継続行か。
func inDefine(lines []string, line int) bool {
	i := line
	for i > 1 && strings.HasSuffix(strings.TrimRight(lines[i-2], " \t\r"), "\\") {
		i--
	}
	return reDefineHead.MatchString(lines[i-1])
}

// includedSources は、ツリーの中で #include されている .c などのソースの名前（小文字）と、
// 取り込んでいるファイル。
func (e *Engine) includedSources(ctx context.Context) map[string]string {
	out := map[string]string{}
	ms, err := search.Search(ctx, search.Options{
		Pattern: `#\s*include\s*"[^"]+\.(c|cc|cpp|cxx)"`, Dir: e.Root, Regex: true, CaseSensitive: true,
		FileGlob: "*.c,*.h,*.cc,*.cpp,*.cxx", ContextLines: -1,
	})
	if err != nil {
		return out
	}
	for _, m := range ms {
		if g := reIncludeSrc.FindStringSubmatch(m.Text); g != nil {
			base := strings.ToLower(filepath.Base(g[1]))
			// 取り込む側が何個もあるとき、rg の出力順ではなく名前順で最初のものを出す
			if by, seen := out[base]; !seen || e.Rel(m.File) < by {
				out[base] = e.Rel(m.File)
			}
		}
	}
	return out
}

// parallelEach は 0..n-1 を、コアの数だけの goroutine で fn に渡す。fn が false を返したら
// （時間切れなど）、その goroutine は次を取らずに終わる。
func parallelEach(n int, fn func(i int) bool) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < max(1, min(n, runtime.GOMAXPROCS(0))); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= n || !fn(i) {
					return
				}
			}
		}()
	}
	wg.Wait()
}

// markCompiledOut は、定義が #if の中にある行に条件を付け、コンパイルされないと分かる
// ものに理由を付ける。分かるのは、#if 0、ツリーのどこでも設定されないフラグだけで決まる
// 単純な条件（#ifdef NOT_USED）、ビルドの設定（--config など）で偽になる条件。
func (e *Engine) markCompiledOut(ctx context.Context, fs []UnusedFunc) {
	if len(fs) == 0 {
		return
	}
	locs := make([]Loc, len(fs))
	for i, f := range fs {
		locs[i] = Loc{File: f.File, Line: f.Line}
	}
	for i, c := range e.condNotes(ctx, locs) {
		if c == nil {
			continue
		}
		fs[i].If = c.If
		switch {
		case hasZeroCond(c.If):
			fs[i].CompiledOut = "under #if 0"
		case c.Built == "no" && len(c.If) == 0:
			// #if の外: ファイルまるごとが設定で外れる（Kbuild の obj-$(CONFIG_X)）
			fs[i].CompiledOut = "the build profile leaves this file out"
			if len(c.Build) > 0 {
				fs[i].CompiledOut += " (" + strings.Join(c.Build, ", ") + ")"
			}
		case c.Built == "no":
			fs[i].CompiledOut = "the build profile turns this #if off"
			if len(c.By) > 0 {
				fs[i].CompiledOut += " (" + strings.Join(c.By, ", ") + ")"
			}
		case c.Likely == "off" && len(c.Unset) > 0:
			fs[i].CompiledOut = strings.Join(c.Unset, ", ") + " is set nowhere in the tree (no #define, no build-file option)"
		}
	}
}

// hasZeroCond は条件の並びに、いつも偽の #if 0（#if (0)、#if false は数えない）があるか。
func hasZeroCond(conds []string) bool {
	for _, c := range conds {
		if t := strings.TrimSpace(c); t == "0" || t == "elif 0" {
			return true
		}
	}
	return false
}

// usedElsewhereMax は、ほかのファイルでの使用を確かめる関数の数の上限（1 回の検索にまとめる）。
const usedElsewhereMax = 200

// markUsedElsewhere は、使われていないとした関数の名前が、ほかのファイルのコードにも
// 出てくるか確かめる。static と読んだのが誤り（前の行の ; の無いマクロの呼び出しの
// static を拾った、など）なら、ほかのファイルから呼ばれている。その名前の関数を自分で
// 定義しているファイル（同じ名前の別の static）は数えない。名前は全部まとめて 1 回の
// 検索で確かめる。確かめられなければ何もしない。
func (e *Engine) markUsedElsewhere(ctx context.Context, fs []UnusedFunc) {
	at := map[string][]int{} // 名前 → fs の添字
	var names []string
	for i, f := range fs {
		if f.Maybe != "" || f.CompiledOut != "" {
			continue
		}
		if _, ok := at[f.Func]; !ok {
			if len(names) == usedElsewhereMax {
				continue
			}
			names = append(names, regexp.QuoteMeta(f.Func))
		}
		at[f.Func] = append(at[f.Func], i)
	}
	if len(names) == 0 {
		return
	}
	ms, err := search.Search(ctx, search.Options{
		Pattern: `\b(?:` + strings.Join(names, "|") + `)\b`, Dir: e.Root, Regex: true, CaseSensitive: true,
		FileGlob: sourceGlob, ContextLines: -1,
	})
	if err != nil {
		return
	}
	defines := map[string]bool{} // ファイル + 名前 → そのファイルが同じ名前の関数を定義している
	found := map[int]string{}
	for _, m := range ms {
		abs := e.Abs(m.File)
		rel := e.Rel(abs)
		for _, id := range reIdentWord.FindAllString(m.Text, -1) {
			for _, i := range at[id] {
				if found[i] != "" || sameFile(rel, fs[i].File) {
					continue
				}
				key := strings.ToLower(abs) + "\x00" + id
				d, seen := defines[key]
				if !seen {
					for _, r := range search.CachedFunctionRanges(abs) {
						if r.Name == id && !r.Table {
							d = true
							break
						}
					}
					defines[key] = d
				}
				// static のプロトタイプ（取り込むヘッダーの `static int f(void);`）は使用ではない
				if d || reStaticWord.MatchString(m.Text) && strings.HasSuffix(strings.TrimSpace(m.Text), ";") || !inCodeAt(abs, m.Line, id) {
					continue
				}
				found[i] = rel + ":" + strconv.Itoa(m.Line)
			}
		}
	}
	for i, where := range found {
		fs[i].Maybe = "its name is used in another file (" + where + "), so it may not be static"
	}
}

// inCodeAt は abs の line 行のコードの部分（コメントと文字列の外）に name が出てくるか。
func inCodeAt(abs string, line int, name string) bool {
	lines, err := search.CachedLines(abs)
	if err != nil || line < 1 || line > len(lines) {
		return false
	}
	code := search.CodeLines(lines[max(0, line-40):line])
	return wordIndex(code[len(code)-1], name) >= 0
}
