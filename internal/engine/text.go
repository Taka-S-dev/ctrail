package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/model"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// SearchOptions はテキスト検索の条件。
type SearchOptions struct {
	Pattern  string
	Dir      string
	Glob     string
	Case     bool
	Word     bool
	Regex    bool
	Encoding string // "" = 自動
	Context  int    // 前後の行数。0 なら付けない
	Limit    int
	Offset   int
}

// Hit はテキスト検索の1件。
type Hit struct {
	File    string   `json:"file"`
	Line    int      `json:"line"`
	Col     int      `json:"col,omitempty"`
	Text    string   `json:"text"`
	Func    string   `json:"func,omitempty"`      // ヒットを囲む関数
	FuncAt  int      `json:"func_line,omitempty"` // その関数の開始行
	Ifdef   []string `json:"ifdef,omitempty"`     // 囲む #if の条件（外側から）
	NonUTF8 bool     `json:"non_utf8,omitempty"`
	// Encoding は UTF-8 でなく読んだ符号化（ASCII でない文字を探したとき: "sjis"、"euc-jp"）
	Encoding string              `json:"encoding,omitempty"`
	Context  []model.SnippetLine `json:"context,omitempty"`
}

type SearchResult struct {
	Pattern    string `json:"pattern"`
	Hits       []Hit  `json:"hits"`
	HasMore    bool   `json:"has_more,omitempty"`
	NextOffset int    `json:"next_offset,omitempty"`
	Hint       string `json:"hint,omitempty"`
}

// 囲む関数を調べるファイル数の上限。検索結果が爆発したときに走査が止まらなくならないため。
const enclosingFuncMaxFiles = 100

// Search は ripgrep でテキストを探す。SJIS / EUC-JP は自動で読み、C 系のヒットには
// 囲む関数と #if の入れ子を付ける（ヒットを関数ごとにまとめてから読めるように）。
func (e *Engine) Search(ctx context.Context, o SearchOptions) (SearchResult, error) {
	res := SearchResult{Pattern: o.Pattern, Hits: []Hit{}}
	if o.Pattern == "" {
		return res, errors.New("pattern is required")
	}
	dir, err := e.Dir(o.Dir)
	if err != nil {
		res.Hint = err.Error()
		return res, nil
	}
	switch o.Encoding {
	case "", "sjis", "euc-jp", "utf-16le", "utf-16be":
	default:
		return res, errors.New("encoding must be one of sjis, euc-jp, utf-16le, utf-16be")
	}
	if o.Offset < 0 {
		o.Offset = 0
	}
	maxFetch := 0
	if o.Limit > 0 {
		maxFetch = o.Offset + o.Limit + 1 // 1件多く取って続きがあるかを知る
	}
	ctxLines := o.Context
	if ctxLines < 0 {
		ctxLines = 0
	} else if ctxLines > SearchMaxContext {
		ctxLines = SearchMaxContext
	}
	opts := search.Options{
		Pattern: o.Pattern,
		Dir:     dir,
		// 大文字を含む語はそのとおりに探す（rg の smart case と同じ）。C の識別子では
		// TRANS_ABORT で pltcl_subtrans_abort が当たるのは雑音
		CaseSensitive: o.Case || hasUpper(o.Pattern, o.Regex),
		WordRegexp:    o.Word,
		Regex:         o.Regex,
		FileGlob:      o.Glob,
		ContextLines:  rgContext(ctxLines),
		MaxResults:    maxFetch,
		Encoding:      o.Encoding,
	}
	matches, err := sortedSearch(ctx, opts)
	if err != nil {
		return res, err
	}
	if o.Limit > 0 && len(matches) > o.Offset+o.Limit {
		res.HasMore = true
		res.NextOffset = o.Offset + o.Limit
		matches = matches[:o.Offset+o.Limit]
	}
	if o.Offset > len(matches) {
		o.Offset = len(matches)
	}
	matches = matches[o.Offset:]

	syms := map[string][]search.Symbol{}
	for _, m := range matches {
		h := Hit{File: e.Rel(m.File), Line: m.Line, Col: m.Col, Text: strings.TrimRight(m.Text, "\r\n"), NonUTF8: m.NonUTF8, Encoding: m.Encoding}
		if isCLike(m.File) {
			if stack, _ := search.ExtractIfdefStack(m.File, m.Line); len(stack) > 0 {
				for _, f := range stack {
					h.Ifdef = append(h.Ifdef, ifdefLabel(f))
				}
			}
			ss, ok := syms[m.File]
			if !ok && len(syms) < enclosingFuncMaxFiles {
				ss, _ = search.ExtractSymbols(m.File)
				syms[m.File] = ss
			}
			for _, s := range ss {
				if s.StartLine <= m.Line && m.Line <= s.EndLine {
					h.Func, h.FuncAt = s.Name, s.StartLine
					break
				}
			}
		}
		if ctxLines > 0 {
			h.Context = m.Snippet
		}
		res.Hits = append(res.Hits, h)
	}
	if len(res.Hits) == 0 {
		switch {
		case o.Glob != "" && !search.GlobMatchesAnyFile(ctx, dir, o.Glob):
			res.Hint = "glob '" + o.Glob + "' matched no files under " + e.Rel(dir) + "; fix the glob before concluding the text does not exist"
		case !o.Regex && looksLikeRegex(o.Pattern):
			res.Hint = "the pattern was searched as LITERAL text but looks like a regex; pass --regex if you meant one"
		}
	}
	return res, nil
}

// searchSortCap は、当たりを全部集めてから並べる上限。これより多ければ、パスの順で読んだ
// rg の答えを使う（rg は 1 本のスレッドで読むが、前から要る分だけで止まる）。
// 後ろのページ（--offset が大きい）は、パスの順の rg がツリーの大半を 1 本のスレッドで
// 読むことになるので、頼まれた件数の searchSortScale 倍（searchSortMax まで）は集めて
// みる。
const (
	searchSortCap   = 2000
	searchSortScale = 4
	searchSortMax   = 20000
)

// sortedSearch は当たりをパスと行の順で返す。rg は複数のスレッドで読むので、そのままの
// 順では --offset のページが呼ぶたびに変わり、当たりが抜けたり重なったりする。
//
// 2 本の rg を同時に走らせ、先に答えが決まったほうを使う:
//   - 複数のスレッドで searchSortCap+1 件（後ろのページはもっと）まで集める rg。上限に届かずに終われば全部が
//     手元にあるので、並べて前から切る（当たりの少ない語は、こちらが速い）
//   - パスの順に読み、要る件数で止まる rg（--sort path）。答えは常に正しい（当たりの
//     多い語は前の方のファイルだけで止まるので、こちらが速い）
//
// 順に走らせると、当たりの多い語は 2 本ぶんの時間がかかっていた。
func sortedSearch(ctx context.Context, opts search.Options) ([]model.Match, error) {
	want := opts.MaxResults
	if want == 0 {
		// 全部を頼まれた。集めてから並べる
		ms, err := search.Search(ctx, opts)
		search.SortMatches(ms)
		return ms, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // 負けたほうの rg を止める

	type answer struct {
		ms  []model.Match
		err error
	}
	allCh, sortCh := make(chan answer, 1), make(chan answer, 1)
	all := opts
	all.MaxResults = max(searchSortCap, min(want*searchSortScale, searchSortMax), want) + 1
	go func() {
		ms, err := search.Search(ctx, all)
		if err == nil && len(ms) >= all.MaxResults {
			// 上限に届いた。全部ではないので、パスの順の答えを待つ
			ms = nil
		}
		allCh <- answer{ms, err}
	}()
	go func() {
		sorted := opts
		sorted.SortPath = true
		ms, err := search.Search(ctx, sorted)
		sortCh <- answer{ms, err}
	}()
	var a answer
	select {
	case a = <-allCh:
		if a.err == nil && a.ms == nil {
			a = <-sortCh
		}
	case a = <-sortCh:
	}
	if a.err != nil {
		return nil, a.err
	}
	search.SortMatches(a.ms)
	if len(a.ms) > want {
		a.ms = a.ms[:want]
	}
	return a.ms, nil
}

// rgContext は前後の行数を search.Options の約束に直す（0 は rg の既定の 6 行になるので -1）。
func rgContext(n int) int {
	if n <= 0 {
		return -1
	}
	return n
}

func ifdefLabel(f model.IfdefFrame) string {
	cond := strings.TrimSpace(f.Condition)
	if cond == "" {
		return fmt.Sprintf("#%s @%d", f.Directive, f.Line)
	}
	return fmt.Sprintf("#%s %s @%d", f.Directive, cond, f.Line)
}

func looksLikeRegex(p string) bool {
	for _, sig := range []string{".*", ".+", `\b`, `\d`, `\w`, `\s`, "(?"} {
		if strings.Contains(p, sig) {
			return true
		}
	}
	return strings.HasPrefix(p, "^") || strings.HasSuffix(p, "$")
}

// FileText はファイルの一部。
type FileText struct {
	File  string   `json:"file"`
	Start int      `json:"start"`
	End   int      `json:"end"`
	Total int      `json:"total_lines"`
	Lines []string `json:"lines"`
}

var binaryExts = map[string]bool{
	".o": true, ".a": true, ".so": true, ".dll": true, ".exe": true, ".lib": true, ".obj": true,
	".bin": true, ".elf": true, ".out": true,
	".zip": true, ".tar": true, ".gz": true, ".xz": true, ".bz2": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".bmp": true, ".ico": true,
	".pdf": true, ".pyc": true, ".class": true,
}

var binaryNames = map[string]bool{"GTAGS": true, "GRTAGS": true, "GPATH": true, "tags": true}

const maxFileSize = 10 * 1024 * 1024

// Read はファイルを読む（SJIS / EUC-JP は UTF-8 に直す）。start/end は 1 始まりで両端を含む。0 は端。
func (e *Engine) Read(file string, start, end int) (FileText, error) {
	abs := e.Abs(file)
	if binaryNames[filepath.Base(abs)] || binaryExts[strings.ToLower(filepath.Ext(abs))] {
		return FileText{}, errors.New("binary file: " + file)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return FileText{}, fmt.Errorf("%s not found under the root %s", file, filepath.ToSlash(e.Root))
	}
	if fi.Size() > maxFileSize {
		return FileText{}, errors.New("file too large (over 10 MB): " + file)
	}
	if looksBinary(abs) {
		return FileText{}, errors.New("binary file: " + file)
	}
	lines, err := search.CachedLines(abs)
	if err != nil {
		return FileText{}, err
	}
	total := len(lines)
	if start < 1 {
		start = 1
	}
	if end < 1 || end > total {
		end = total
	}
	if start > end && total > 0 {
		return FileText{}, fmt.Errorf("start %d is past end %d (the file has %d lines)", start, end, total)
	}
	out := FileText{File: e.Rel(abs), Start: start, End: end, Total: total, Lines: []string{}}
	for i := start; i <= end && i <= total; i++ {
		out.Lines = append(out.Lines, strings.ToValidUTF8(lines[i-1], "?"))
	}
	return out, nil
}

func looksBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	buf = buf[:n]
	if bytes.HasPrefix(buf, []byte{0xFF, 0xFE}) || bytes.HasPrefix(buf, []byte{0xFE, 0xFF}) {
		return false
	}
	return bytes.IndexByte(buf, 0) >= 0
}

// Body は関数の本体。Blocks があるときは switch の一部の case だけ。
type Body struct {
	File   string  `json:"file"`
	Start  int     `json:"start_line"`
	End    int     `json:"end_line"`
	Body   string  `json:"body,omitempty"`
	Blocks []Block `json:"blocks,omitempty"`
}

type Block struct {
	Label string `json:"label,omitempty"`
	Start int    `json:"start_line"`
	End   int    `json:"end_line"`
	Body  string `json:"body"`
}

// BodyOptions は関数本体を取る位置と、取る範囲の絞り方。
type BodyOptions struct {
	Word       string
	File       string
	Line       int
	At         []int  // この行を含む case だけ
	Containing string // この語を含む case だけ
}

// FuncBody は関数の本体を返す。word だけなら定義を引いてから読む。
// At / Containing を渡すと、巨大な switch の中の該当 case だけを返す。
func (e *Engine) FuncBody(ctx context.Context, o BodyOptions) (Body, error) {
	file, line := o.File, o.Line
	if file == "" || line < 1 {
		if o.Word == "" {
			return Body{}, errors.New("pass a function name, or file and line")
		}
		loc, err := e.ResolveFunc(ctx, o.Word)
		if err != nil {
			return Body{}, err
		}
		file, line = loc.File, loc.Line
	}
	abs := e.Abs(file)
	if len(o.At) > 0 || o.Containing != "" {
		var blocks []search.CaseBlock
		var err error
		if len(o.At) > 0 {
			blocks, err = search.ExtractCaseBlocksAt(abs, o.At)
		} else {
			blocks, err = search.ExtractCaseBlocks(abs, line, o.Containing)
		}
		if err != nil {
			return Body{}, err
		}
		b := Body{File: e.Rel(abs)}
		for _, c := range blocks {
			b.Blocks = append(b.Blocks, Block{Label: c.Label, Start: c.StartLine, End: c.EndLine, Body: c.Body})
		}
		return b, nil
	}
	body, s, en, err := search.ExtractFuncBody(abs, line)
	if err != nil {
		return Body{}, err
	}
	return Body{File: e.Rel(abs), Start: s, End: en, Body: body}, nil
}

// Outline はファイルの中の定義の一覧。
type Outline struct {
	File    string       `json:"file"`
	Symbols []OutlineSym `json:"symbols"`
	// Others は関数以外の定義（マクロ、型、関数の外の変数、プロトタイプ）
	Others []OutlineItem `json:"others,omitempty"`
}

type OutlineSym struct {
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
	Start  int    `json:"start_line"`
	End    int    `json:"end_line"`
}

// Symbols はファイルの関数と、その行の範囲。関数以外の定義（マクロ、型、変数）も種類ごとに
// 添える（ctags があれば）。
func (e *Engine) Symbols(file string) (Outline, error) {
	abs := e.Abs(file)
	if _, err := os.Stat(abs); err != nil {
		return Outline{}, fmt.Errorf("%s not found under the root %s", file, filepath.ToSlash(e.Root))
	}
	syms, err := search.ExtractSymbols(abs)
	if err != nil {
		return Outline{}, err
	}
	out := Outline{File: e.Rel(abs), Symbols: []OutlineSym{}}
	for _, s := range syms {
		out.Symbols = append(out.Symbols, OutlineSym{Name: s.Name, Detail: s.Detail, Start: s.StartLine, End: s.EndLine})
	}
	out.Others = outlineOthers(context.Background(), abs)
	return out, nil
}

// IfdefResult は1行を囲む条件付きコンパイルの入れ子。
type IfdefResult struct {
	File    string             `json:"file"`
	Line    int                `json:"line"`
	Guarded bool               `json:"guarded"`
	Frames  []model.IfdefFrame `json:"frames"`
	// Build はファイルまるごとのビルドの条件（Kbuild の obj-$(CONFIG_X) += foo.o など。
	// 外側のディレクトリから）。Kbuild のツリーでなければ nil（読まない）
	Build *search.FileGate `json:"build,omitempty"`
	// Profile はビルドの設定で評価した答え（設定があるときだけ）
	Profile *IfdefAnswer `json:"profile,omitempty"`
}

// IfdefAnswer は行がビルドの設定でコンパイルされるか。
type IfdefAnswer struct {
	// State は "active"（コンパイルされる）、"inactive"（切れている）、"unknown"
	State string `json:"state"`
	// By は決め手の名前と設定での値（unknown なら、設定に無い名前）
	By []string `json:"by,omitempty"`
	// Frames は Frames の各段（その分岐）の値。"true" / "false" / "unknown"
	Frames []string `json:"frames,omitempty"`
	// BuildFrames は Build の各段の値。"true" / "false" / "unknown"
	BuildFrames []string `json:"build_frames,omitempty"`
	// Sources は設定の出どころ
	Sources []string `json:"sources,omitempty"`
	// Unchecked は、ビルドのファイルがツリーに無くて条件を読めなかった上のディレクトリ。
	// State が active でも、読んだ所までの答え（そこの条件で切れているかもしれない）
	Unchecked []string `json:"unchecked,omitempty"`
}

// Ifdef は行を囲む #if / #ifdef を外側から並べる。Kbuild のツリーなら、ファイルが
// ビルドされる条件（obj-$(CONFIG_X) += foo.o）も外側の段として添える。ビルドの設定が
// あれば、その行がコンパイルされるかも答える（設定に無い名前で決まらなければ unknown）。
func (e *Engine) Ifdef(ctx context.Context, file string, line int) (IfdefResult, error) {
	abs := e.Abs(file)
	stack, err := search.ExtractIfdefStack(abs, line)
	if err != nil {
		return IfdefResult{}, err
	}
	if stack == nil {
		stack = []model.IfdefFrame{}
	}
	res := IfdefResult{File: e.Rel(abs), Line: line, Guarded: len(stack) > 0, Frames: stack}
	if g := e.fileGate(abs); g != nil && (len(g.Frames) > 0 || g.Stop != "") {
		res.Build = g
	}
	if p := e.ActiveProfile(ctx); p != nil {
		ba, err := e.builtAt(p, abs, line)
		if err != nil {
			return res, err
		}
		a := &IfdefAnswer{Sources: p.Sources}
		var built string
		built, a.By = builtNote(ba)
		a.State = map[string]string{"yes": "active", "no": "inactive", "unknown": "unknown"}[built]
		for _, f := range stack {
			s := "unknown"
			if b, ok := p.EvalBranch(abs, f.Line); ok {
				s = b.State.String()
			}
			a.Frames = append(a.Frames, s)
		}
		for _, s := range ba.gateFrames {
			a.BuildFrames = append(a.BuildFrames, s.String())
		}
		if a.State == "active" && res.Build != nil {
			a.Unchecked = res.Build.Unread
		}
		res.Profile = a
	}
	return res, nil
}

// hasUpper は s に大文字があるか。正規表現なら `\S`、`\W`、`\D` のような \ の後ろの文字は
// 数えない（大文字の字ではなく、文字の種類の指定）。
func hasUpper(s string, regex bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if regex && c == '\\' {
			i++
			continue
		}
		if c >= 'A' && c <= 'Z' {
			return true
		}
	}
	return false
}
