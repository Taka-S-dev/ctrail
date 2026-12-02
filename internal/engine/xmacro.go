package engine

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 並びを書いたヘッダーを表の初期化子の中で取り込む書き方（X マクロ）を読む:
//
//	#define PG_RMGR(symname,name,redo,desc,...) { name, redo, desc, ... },
//	RmgrData RmgrTable[] = {
//	#include "access/rmgrlist.h"      ← PG_RMGR(RM_HEAP_ID, "Heap", heap_redo, ...) が並ぶ
//	};
//
// 表の中身はヘッダーにあり、ヘッダーの行は関数の外の登録にしか見えない。取り込む側の
// ファイルで #include より前に定義したマクロでヘッダーの行を展開し、#include の行を
// その展開に置き換えて表を読む（tableLines）。行の数は変えないので、表の宣言の行と
// ほかの要素の行はそのまま。ヘッダーの行を指す名前の使用は、取り込んでいる表の要素と
// して返す（xmacroSites）。

// xInclude は表の初期化子の中の #include 1 つと、その展開。
type xInclude struct {
	header  string // 取り込むヘッダー（root からの相対）
	table   string // 表の名前
	decl    int    // 表の宣言の行
	entries []xEntry
}

// xEntry はヘッダーの中でマクロを呼んでいる 1 か所（start〜end 行）の展開。
type xEntry struct {
	start, end int
	text       string
}

// xFile はファイル 1 つの、表の中の #include の展開（無ければ incs が空で lines は nil）。
type xFile struct {
	stamp search.FileStamp
	lines []string
	incs  map[int]*xInclude // #include の行 → 展開
}

var (
	xFiles   sync.Map // FileKey → *xFile
	xHeaders sync.Map // FileKey + 索引の世代 → []xUser

	reXInclude  = regexp.MustCompile(`^\s*#\s*include\s*["<]([^">]+)[">]`)
	reUndefLine = regexp.MustCompile(`^\s*#\s*undef\s+([A-Za-z_]\w*)`)
)

// tableLines は表を読むための file の行。表の初期化子の中の #include を、その行の上で
// 定義したマクロで展開したヘッダーの中身に置き換える（無ければ file の行そのまま）。
func (e *Engine) tableLines(absFile string) ([]string, error) {
	x := e.xFileOf(absFile)
	if x.lines != nil {
		return x.lines, nil
	}
	return search.CachedLines(absFile)
}

// xFileOf は absFile の表の中の #include を読む（ファイルの印で控える）。
func (e *Engine) xFileOf(absFile string) *xFile {
	key := search.FileKey(absFile)
	st := search.StatFileStamp(absFile)
	if v, ok := xFiles.Load(key); ok && v.(*xFile).stamp == st {
		return v.(*xFile)
	}
	x := &xFile{stamp: st, incs: map[int]*xInclude{}}
	defer xFiles.Store(key, x)
	lines, err := search.CachedLines(absFile)
	if err != nil {
		return x
	}
	var tables []search.FuncRange
	for _, fr := range search.CachedFunctionRanges(absFile) {
		if fr.Table {
			tables = append(tables, fr)
		}
	}
	if len(tables) == 0 {
		return x
	}
	var nodes []search.IncludeNode
	resolved, copied := false, false
	out := lines
	for _, fr := range tables {
		for n := fr.Start + 1; n < fr.End && n <= len(lines); n++ {
			if !reXInclude.MatchString(lines[n-1]) {
				continue
			}
			if !resolved {
				nodes, _ = search.GetFileIncludes(absFile, e.Root)
				resolved = true
			}
			header := ""
			for _, nd := range nodes {
				for _, l := range nd.Lines {
					if l == n {
						header = filepath.ToSlash(nd.ID)
					}
				}
			}
			if header == "" {
				continue
			}
			macros := localMacros(lines[:n-1])
			if len(macros) == 0 {
				continue
			}
			entries := expandList(e.Abs(header), macros)
			if len(entries) == 0 {
				continue
			}
			x.incs[n] = &xInclude{header: header, table: fr.Name, decl: fr.Start, entries: entries}
			if !copied {
				out, copied = append([]string(nil), lines...), true
			}
			parts := make([]string, len(entries))
			for i, en := range entries {
				parts[i] = en.text
			}
			out[n-1] = strings.Join(parts, " ")
		}
	}
	if len(x.incs) > 0 {
		x.lines = out
	}
	return x
}

// localMacros は lines（ファイルの頭から #include の前まで）で定義され、消されていない
// 関数形式のマクロ。
func localMacros(lines []string) map[string]*ppMacro {
	out := map[string]*ppMacro{}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimLeft(l, " \t")
		if !strings.HasPrefix(t, "#") {
			continue
		}
		if m := reUndefLine.FindStringSubmatch(l); m != nil {
			delete(out, m[1])
			continue
		}
		full := l
		for strings.HasSuffix(strings.TrimRight(full, " \t\r"), "\\") && i+1 < len(lines) {
			full = strings.TrimSuffix(strings.TrimRight(full, " \t\r"), "\\") + " " + lines[i+1]
			i++
		}
		full = stripCommentsKeepQuotes(full)
		if m, ok := parseDefine(full); ok && m.Func {
			mm := m
			out[m.Name] = &mm
		}
	}
	return out
}

// expandList は並びのヘッダーの、macros のどれかを呼んでいる所を展開する。
func expandList(absHeader string, macros map[string]*ppMacro) []xEntry {
	raw, err := search.CachedLines(absHeader)
	if err != nil {
		return nil
	}
	code, lits := search.CodeLinesLits(raw)
	lookup := func(n string) (*ppMacro, bool) {
		m, ok := macros[n]
		return m, ok
	}
	var out []xEntry
	for i := 0; i < len(code); i++ {
		t := strings.TrimSpace(code[i])
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		start := i + 1
		// 呼び出しが閉じるまで（括弧の数）次の行をつなぐ
		text := t
		for depth := parenDepth(text); depth > 0 && i+1 < len(code) && i+1-start < 20; depth = parenDepth(text) {
			i++
			text += " " + strings.TrimSpace(code[i])
		}
		toks := lexPP(fullLits(text, lits))
		called := false
		for k, tk := range toks {
			if tk.kind == 'i' && macros[tk.text] != nil && k+1 < len(toks) && toks[k+1].text == "(" {
				called = true
				break
			}
		}
		if !called {
			continue
		}
		x := &ppExpander{lookup: lookup}
		out = append(out, xEntry{start: start, end: i + 1, text: renderPP(x.expand(toks, false))})
	}
	return out
}

func parenDepth(s string) int {
	return strings.Count(s, "(") - strings.Count(s, ")")
}

// xUser はヘッダーを表の初期化子の中で取り込んでいる所 1 つ。
type xUser struct {
	file string // 取り込むファイル（絶対パス）
	line int    // #include の行
	inc  *xInclude
}

// xUsersOf は absHeader を表の初期化子の中で取り込み、展開して読める所。
func (e *Engine) xUsersOf(ctx context.Context, absHeader string) []xUser {
	rel := e.Rel(absHeader)
	key := search.FileKey(rel) + "\x00" + strconv.FormatUint(search.IndexGen(e.Root), 10)
	if v, ok := xHeaders.Load(key); ok {
		return v.([]xUser)
	}
	base := filepath.Base(rel)
	ms, err := search.Search(ctx, search.Options{
		Pattern: `^\s*#\s*include\s*["<]([^">]*/)?` + regexp.QuoteMeta(base) + `[">]`, Dir: e.Root, Regex: true,
		CaseSensitive: true, FileGlob: sourceGlob, ContextLines: -1, MaxPerFile: 20,
	})
	if err != nil {
		return nil
	}
	var out []xUser
	for _, m := range ms {
		x := e.xFileOf(m.File)
		inc := x.incs[m.Line]
		if inc == nil || !search.SamePath(inc.header, rel) {
			continue
		}
		out = append(out, xUser{file: m.File, line: m.Line, inc: inc})
	}
	if ctx.Err() == nil {
		xHeaders.Store(key, out)
	}
	return out
}

// xmacroSites は、ヘッダーの中の関数の外の使用（並びの行）のうち、表の初期化子の中で
// 取り込まれて表の要素になるものを、その表の中の使用に置き換える。どの表の展開にも
// word が出なければ、元のまま（登録）残す。
func (e *Engine) xmacroSites(ctx context.Context, word string, sites []search.CallSite) []search.CallSite {
	var out []search.CallSite
	reWord := regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`)
	changed := false
	for _, s := range sites {
		if s.Func != "" || s.Table || !isHeader(e.Rel(s.File)) {
			out = append(out, s)
			continue
		}
		var got []search.CallSite
		for _, u := range e.xUsersOf(ctx, e.Abs(s.File)) {
			for _, en := range u.inc.entries {
				if s.CallLine < en.start || s.CallLine > en.end || !reWord.MatchString(en.text) {
					continue
				}
				got = append(got, search.CallSite{
					File: u.file, Func: u.inc.table, Line: u.inc.decl, CallLine: u.line, Table: true, Indirect: true,
					Text: strings.TrimSpace(s.Text) + "  /* " + e.Rel(s.File) + ":" + strconv.Itoa(s.CallLine) + " via #include */",
				})
			}
		}
		if len(got) == 0 {
			out = append(out, s)
			continue
		}
		changed = true
		out = append(out, got...)
	}
	if !changed {
		return sites
	}
	return out
}

// xmacroAt は表の要素が #include の展開から来たとき、fn を書いたヘッダーの行を返す。
func (e *Engine) xmacroAt(absFile string, line int, fn string) (Loc, bool) {
	inc := e.xFileOf(absFile).incs[line]
	if inc == nil {
		return Loc{}, false
	}
	reWord := regexp.MustCompile(`\b` + regexp.QuoteMeta(fn) + `\b`)
	for _, en := range inc.entries {
		if reWord.MatchString(en.text) {
			return Loc{File: inc.header, Line: en.start}, true
		}
	}
	return Loc{}, false
}

// fullLits は CodeLinesLits が印に置き換えた文字列と文字のリテラルを元に戻す。
func fullLits(s string, lits []string) string {
	if !strings.ContainsRune(s, search.LitMark) {
		return s
	}
	var b strings.Builder
	for {
		i := strings.IndexRune(s, search.LitMark)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		rest := s[i+len(string(search.LitMark)):]
		j := strings.IndexRune(rest, search.LitEnd)
		n, err := strconv.Atoi(rest[:max(j, 0)])
		if j < 0 || err != nil || n < 0 || n >= len(lits) {
			b.WriteString(`""`)
			if j < 0 {
				return b.String()
			}
		} else {
			b.WriteString(lits[n])
		}
		s = rest[j+len(string(search.LitEnd)):]
	}
}
