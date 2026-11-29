package engine

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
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
	pasted := e.pastedFragments(ctx)
	var cands [][]pasteCand
	includedSrc := e.includedSources(ctx)
	for _, f := range files {
		if ctx.Err() != nil || time.Now().After(deadline) {
			res.Truncated = true
			break
		}
		res.Files++
		got, cs := e.unusedIn(f, pasted)
		// ほかの .c に #include される .c（postgres の regc_*.c）の static は、取り込む側で使われる
		if by, ok := includedSrc[strings.ToLower(filepath.Base(f))]; ok {
			for i := range got {
				if got[i].Maybe == "" {
					got[i].Maybe = "this file is #included by " + by
				}
			}
		}
		res.Funcs = append(res.Funcs, got...)
		cands = append(cands, cs...)
	}
	e.markPasted(ctx, res.Funcs, cands)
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
// 2 つ目の戻り値は、関数ごとの ## で名前を作れる形（markPasted で確かめる）。
func (e *Engine) unusedIn(abs string, pasted []string) ([]UnusedFunc, [][]pasteCand) {
	lines, err := search.CachedLines(abs)
	if err != nil {
		return nil, nil
	}
	code := search.CodeLines(lines)
	frs := search.CachedFunctionRanges(abs)
	// "..." で取り込むファイルのうち、このファイルの隣から見つかるもの（Linux の
	// tree.c が取り込む tree_nocb.h のように、static 関数を使う本体の一部を分けたもの）と、
	// .c などヘッダーでないもの（生成されるコードを取り込む形）の中身も、このファイルとして見る
	var extra [][]string
	missing := ""
	for _, l := range lines {
		m := reIncludeSrc.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		p := filepath.Join(filepath.Dir(abs), filepath.FromSlash(m[1]))
		if inc, err := search.CachedLines(p); err == nil {
			extra = append(extra, search.CodeLines(inc))
		} else if !isHeader(m[1]) && missing == "" {
			missing = m[1]
		}
	}
	var out []UnusedFunc
	var cands [][]pasteCand
	for _, fr := range frs {
		if fr.Table || !isStaticDef(abs, signatureNameLine(lines, fr)) {
			continue
		}
		reName := regexp.MustCompile(`\b` + regexp.QuoteMeta(fr.Name) + `\b`)
		reProto := regexp.MustCompile(`\b` + regexp.QuoteMeta(fr.Name) + `\s*\([^{]*\)\s*;\s*$`)
		used := false
		for i, l := range code {
			n := i + 1
			// 自分の本体（再帰も使われている内に入らない）。#ifdef / #else で同じ名前の定義が
			// 2 つあるときは、もう片方の本体も
			if inSameNamed(frs, fr.Name, n) {
				continue
			}
			// コメント・文字列・#if 0 の中の出現は数えない（CodeLines が落としている）。
			// ただし CodeLines は #define の行も空にするので、マクロの本体の中の使用
			// （`#define SH_ALLOCATE pagetable_allocate`）は元の行で見る
			if !reName.MatchString(l) {
				if inDefine(lines, n) && reName.MatchString(reLineComment.ReplaceAllString(reBlockComment.ReplaceAllString(lines[i], " "), "")) {
					used = true
					break
				}
				continue
			}
			// 関数の外のプロトタイプ宣言は使っている内に入らない。名前の前に ( = , があれば
			// 宣言ではなく、マクロの引数などの中の使用（DEFINE_CLASS(x, T, unlock_timer(_T), ...);）
			// 引数が次の行に続くプロトタイプ（`static int f(int a,` / `int b);`）は ; まで読む
			joined := l
			for k := i + 1; k < len(code) && k < i+6 && !strings.ContainsAny(joined, ";{"); k++ {
				joined += " " + code[k]
			}
			if loc := reName.FindStringIndex(l); loc != nil && reProto.MatchString(joined) && !inFuncRanges(frs, n) &&
				!strings.ContainsAny(l[:loc[0]], "(=,") {
				continue
			}
			used = true
			break
		}
		for _, inc := range extra {
			for _, l := range inc {
				// 取り込むヘッダーのプロトタイプ（`static int helper(void);`）は使用ではない
				if !used && reName.MatchString(l) && !reProto.MatchString(l) {
					used = true
				}
			}
		}
		if used {
			continue
		}
		u := UnusedFunc{Func: fr.Name, File: e.Rel(abs), Line: signatureNameLine(lines, fr)}
		if strings.Contains(strings.Join(lines[fr.Start-1:signatureNameLine(lines, fr)], " "), "__maybe_unused") {
			u.Marked = true
		}
		cands = append(cands, pasteCands(fr.Name, pasted))
		if u.Maybe == "" {
			// 文字列の中だけに名前がある（`__attribute__((alias("foo")))`、asm の "call foo"）
			reInStr := regexp.MustCompile(`"[^"]*\b` + regexp.QuoteMeta(fr.Name) + `\b[^"]*"`)
			for _, l := range lines {
				if reInStr.MatchString(l) {
					u.Maybe = "named inside a string (alias, asm or a lookup by name?)"
					break
				}
			}
		}
		if u.Maybe == "" && missing != "" {
			u.Maybe = "the file includes " + missing + ", which is not in the tree (generated by the build?)"
		}
		out = append(out, u)
	}
	return out, cands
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
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(fr.Name) + `\s*\(`)
	for i := fr.Start; i <= fr.End && i <= len(lines); i++ {
		if re.MatchString(lines[i-1]) {
			return i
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

// pastedFragments は、ツリーのマクロが ## でつなぐ名前の断片（`_name##_map_lookup_batch` の
// `_map_lookup_batch`）。その断片で始まるか終わる関数は、文字に名前が出なくても、マクロが
// 組み立てた名前で使われているかもしれない。
func (e *Engine) pastedFragments(ctx context.Context) []string {
	ms, err := search.Search(ctx, search.Options{
		Pattern: `##`, Dir: e.Root, Regex: false, CaseSensitive: true,
		FileGlob: sourceGlob, ContextLines: -1,
	})
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range ms {
		for _, re := range []*regexp.Regexp{rePastedAfter, rePastedBefore} {
			for _, g := range re.FindAllStringSubmatch(m.Text, -1) {
				// 短い断片はマクロの引数の名前（x##_fn の x）のことが多い。`_` を含むもの
				// （op_##n の op_、x##_fn の _fn）は短くても名前の一部
				if f := g[1]; !seen[f] && pastedPart(f) {
					seen[f] = true
					out = append(out, f)
				}
			}
		}
	}
	return out
}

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
