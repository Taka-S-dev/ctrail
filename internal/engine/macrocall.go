package engine

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/model"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ラッパーマクロ（`#define CALL_FOO(x) foo(x)`）越しの呼び出し。マクロを呼んでいる所は、
// 文字の上では foo を呼んでいないので、呼び出し元にも呼び出し先にも出なかった。
// マクロの本体を読み、1〜2 段だけ展開して結び付ける（引数の置き換えや ## はしない）。

// macroDef はマクロの定義1つ。
type macroDef struct {
	Name   string
	File   string // root からの相対
	Line   int    // #define の行
	Params []string
	Func   bool   // 関数形式（名前の直後に括弧。引数が無い `F()` も含む）
	Body   string // 継続行をつないだ本体（コメントは落とす）
}

var reDefineHead = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_]\w*)(\(([^)]*)\))?`)

// macroAt は file の line 行を含む #define を返す（継続行の途中でもよい）。
func macroAt(absFile string, line int) (macroDef, bool) {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return macroDef{}, false
	}
	start := line
	for start > 1 && strings.HasSuffix(strings.TrimRight(lines[start-2], " \t\r"), "\\") {
		start--
	}
	m := reDefineHead.FindStringSubmatch(lines[start-1])
	if m == nil {
		return macroDef{}, false
	}
	d := macroDef{Name: m[1], Line: start, Func: m[2] != ""}
	if m[2] != "" {
		for _, p := range strings.Split(m[3], ",") {
			if p = strings.TrimSpace(p); p != "" {
				d.Params = append(d.Params, p)
			}
		}
	}
	// 元の行から読む（コメントと文字列を落とした行では、#define とその継続行は空になる）
	var b strings.Builder
	for i := start; i <= len(lines) && i < start+200; i++ {
		l := strings.TrimRight(reLineComment.ReplaceAllString(reBlockComment.ReplaceAllString(lines[i-1], " "), ""), " \t\r")
		cont := strings.HasSuffix(l, "\\")
		l = strings.TrimSuffix(l, "\\")
		if i == start {
			l = reDefineHead.ReplaceAllString(l, "")
		}
		b.WriteString(l + " ")
		if !cont {
			break
		}
	}
	d.Body = b.String()
	return d, true
}

var reCallName = regexp.MustCompile(`([A-Za-z_]\w*)\s*\(`)

var (
	reBlockComment = regexp.MustCompile(`/\*.*?\*/`)
	reLineComment  = regexp.MustCompile(`//.*$`)
)

// calls はマクロの本体で呼んでいる名前（引数の名前、C の語、自分自身は除く）。
func (d macroDef) calls() []string {
	skip := map[string]bool{d.Name: true, "if": true, "while": true, "for": true, "switch": true, "return": true,
		"sizeof": true, "do": true, "typeof": true, "__typeof__": true, "_Generic": true, "defined": true}
	for _, p := range d.Params {
		skip[strings.TrimSuffix(p, "...")] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, m := range reCallName.FindAllStringSubmatch(d.Body, -1) {
		if n := m[1]; !skip[n] && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

const (
	macroHitLimit   = 500 // マクロの本体らしい行を探す上限
	macroWrapperMax = 8   // 辿るラッパーマクロの数の上限
)

// macrosCalling は word を本体で呼んでいるマクロを返す。参照を全部解決すると、kfree の
// ように参照が何千もある名前で秒単位かかるので、#define の行と、`\` で続く行だけを
// rg で直接探す（複数行のマクロの最後の行は見えない）。
func (e *Engine) macrosCalling(ctx context.Context, word, dir string) []macroDef {
	scope, err := e.Dir(dir)
	if err != nil {
		return nil
	}
	w := regexp.QuoteMeta(word)
	var ms []model.Match
	// 索引があれば、その参照の行から探す（gtags はマクロの本体の行も、継続行も参照として
	// 持つ）。木全体を rg で読むと、ファイルがまだ OS に読まれていない最初の 1 回は秒単位
	// かかり、時間の上限で切れて「調べきれなかった」になる
	if refs, ok := search.GtagsRawRefLines(ctx, word, e.Root); ok {
		prefix := strings.ToLower(filepath.ToSlash(scope)) + "/"
		for _, h := range refs {
			if scope != e.Root && !strings.HasPrefix(strings.ToLower(filepath.ToSlash(h.File)), prefix) {
				continue
			}
			// 行の文字は索引の出力にある。#define の行と継続行だけを読む
			t := strings.TrimSpace(h.Text)
			if !strings.HasPrefix(t, "#") && !strings.HasSuffix(t, "\\") {
				continue
			}
			ms = append(ms, model.Match{File: h.File, Line: h.Line, Text: h.Text})
		}
	} else {
		// 行末の `\` は Search を通すと `$` で合わせられない（出力の行の終わりの扱い）ので、
		// 行のどこかの `\` で探し、行末かどうかはここで確かめる
		ms, err = search.Search(ctx, search.Options{
			Pattern: `^\s*#\s*define\s.*\b` + w + `\s*\(|\b` + w + `\s*\(.*\\`,
			Dir:     scope, Regex: true, CaseSensitive: true,
			FileGlob: sourceGlob, ContextLines: -1, MaxPerFile: macroHitLimit,
		})
		if err != nil {
			return nil
		}
	}
	reCall := regexp.MustCompile(`\b` + w + `\s*\(`)
	var out []macroDef
	seen := map[string]bool{}
	for _, m := range ms {
		t := strings.TrimRight(m.Text, " \t\r\n")
		if !strings.HasPrefix(strings.TrimSpace(t), "#") && !strings.HasSuffix(t, "\\") {
			continue
		}
		d, ok := macroAt(m.File, m.Line)
		if !ok || d.Name == word || seen[d.Name] {
			continue
		}
		// 本体で word を呼んでいること（コメントの中や、#define word(...) の見出しではない）
		if !reCall.MatchString(d.Body) {
			continue
		}
		seen[d.Name] = true
		d.File = e.Rel(m.File)
		out = append(out, d)
		if len(out) == macroWrapperMax {
			break
		}
	}
	return out
}

// macroBudget はラッパーマクロの呼び出し元を引くのに使う時間。生成用のマクロ
// （DEFINE_FREE(kfree, ...)）は呼び出し元を引いても何も残らないことが多く、参照の多い
// 名前では待たされるだけになるので、上限で切って「調べきれなかった」と言う。
const macroBudget = 1500 * time.Millisecond

// macroCallerSites は word を呼ぶマクロ（2 段まで: マクロを呼ぶマクロも）を呼んでいる所を
// 返す。各行の via はそのマクロの名前。第3戻り値は時間の上限で切ったこと。
func (e *Engine) macroCallerSites(ctx context.Context, word, dir, glob string) ([]search.CallSite, []string, bool) {
	ctx, cancel := context.WithTimeout(ctx, macroBudget)
	defer cancel()
	var sites []search.CallSite
	var via []string
	seen := map[string]bool{word: true}
	frontier := []string{word}
	for level := 0; level < 2 && len(frontier) > 0 && ctx.Err() == nil; level++ {
		var defs []macroDef
		for _, w := range frontier {
			for _, d := range e.macrosCalling(ctx, w, dir) {
				if !seen[d.Name] {
					seen[d.Name] = true
					defs = append(defs, d)
				}
			}
		}
		got := make([][]search.CallSite, len(defs))
		var wg sync.WaitGroup
		for i, d := range defs {
			wg.Add(1)
			go func(i int, name string) {
				defer wg.Done()
				ss, _, _, err := e.callerSites(ctx, name, dir, glob)
				if err == nil {
					got[i] = ss
				}
			}(i, d.Name)
		}
		wg.Wait()
		var next []string
		for i, d := range defs {
			next = append(next, d.Name)
			for _, s := range got[i] {
				if s.Func == "" {
					continue // マクロの定義の中（次の段で拾う）や、関数の外での使用
				}
				sites = append(sites, s)
				via = append(via, d.Name)
			}
		}
		frontier = next
	}
	return sites, via, ctx.Err() != nil
}

// macroCallees はマクロ name（定義は def）の本体で呼んでいる関数を返す（中のマクロも
// 1 段だけ展開する）。索引に関数の定義がある名前だけ。
func (e *Engine) macroCallees(ctx context.Context, name string, def Loc) []string {
	var out []string
	seen := map[string]bool{name: true}
	var walk func(d macroDef, depth int)
	walk = func(d macroDef, depth int) {
		for _, c := range d.calls() {
			if seen[c] || len(out) >= 10 {
				continue
			}
			seen[c] = true
			if l := e.linkageOf(ctx, c); len(l.defs) > 0 {
				out = append(out, c)
				continue
			}
			if depth > 0 {
				continue
			}
			// 中のマクロをもう 1 段（索引だけを引く）
			for _, h := range e.indexDefs(ctx, c) {
				abs := e.Abs(h.File)
				line, ok := indexLine(abs, c, h)
				if !ok {
					continue
				}
				if inner, ok := macroAt(abs, line); ok && inner.Name == c {
					walk(inner, depth+1)
					break
				}
			}
		}
	}
	if d, ok := macroAt(e.Abs(def.File), def.Line); ok {
		walk(d, 0)
	}
	return out
}
