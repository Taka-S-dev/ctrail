package engine

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ソースをソースに #include する書き方（postgres の regexec.c が `#include "rege_dfa.c"`、
// regcomp.c が regc_lex.c や regc_nfa.c を取り込む）。取り込まれたファイルは取り込む側と
// 1 つの翻訳単位になるので、片方の static はもう片方から呼べる。static は「そのファイルの
// 中からしか呼べない」とだけ見ると、rege_dfa.c からの呼び出しが「別のファイルの static」に
// なり、呼び出し元から消え、呼び出し先は「見えない」になっていた。
//
// 同じ単位と言うのは次の 2 つ:
//   - 片方がもう片方を（ヘッダーでないファイルとして）直接・間接に #include している
//   - 同じフォルダの 2 つを、そのフォルダの同じファイルが取り込んでいる（regcomp.c の下の
//     regc_lex.c と regc_nfa.c）
// 別のフォルダのファイルから取り込まれる形は、ツリー全体を読まないと分からないので見ない。

// srcIncludes はファイルが取り込む、ヘッダーでないファイル（root からの相対）の控え。
type srcIncludes struct {
	stamp search.FileStamp
	incs  []string
}

var srcIncludeCache sync.Map // abs → srcIncludes

// sourceIncludes は abs が `#include "..."` で取り込む、ヘッダーでないファイル（.c、.y など。
// root からの相対）。ツリーに無いものは入れない。
func (e *Engine) sourceIncludes(abs string) []string {
	st := search.StatFileStamp(abs)
	if v, ok := srcIncludeCache.Load(abs); ok && v.(srcIncludes).stamp == st {
		return v.(srcIncludes).incs
	}
	var incs []string
	if lines, err := search.CachedLines(abs); err == nil {
		for _, l := range lines {
			t := strings.TrimLeft(l, " \t")
			if !strings.HasPrefix(t, "#") {
				continue
			}
			m := reIncludeSrc.FindStringSubmatch(l)
			if m == nil || isHeader(m[1]) {
				continue
			}
			p := filepath.Join(filepath.Dir(abs), filepath.FromSlash(m[1]))
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				incs = append(incs, e.Rel(p))
			}
		}
	}
	srcIncludeCache.Store(abs, srcIncludes{stamp: st, incs: incs})
	return incs
}

// includesSource は from（root からの相対）が to をヘッダーでないファイルとして直接・間接に
// 取り込むか（取り込まれたファイルがさらに取り込むものも、数段まで）。
func (e *Engine) includesSource(from, to string) bool {
	seen := map[string]bool{}
	cur := []string{from}
	for depth := 0; depth < 4 && len(cur) > 0; depth++ {
		var next []string
		for _, f := range cur {
			for _, inc := range e.sourceIncludes(e.Abs(f)) {
				if exactFile(inc, to) {
					return true
				}
				if !seen[inc] {
					seen[inc] = true
					next = append(next, inc)
				}
			}
		}
		cur = next
	}
	return false
}

// sameUnit は、ヘッダーでない 2 つのファイル（root からの相対）が同じ翻訳単位になるか
// （同じファイルか、上の取り込みでつながるか）。
func (e *Engine) sameUnit(a, b string) bool {
	if exactFile(a, b) {
		return true
	}
	if isHeader(a) || isHeader(b) {
		return false
	}
	if e.includesSource(a, b) || e.includesSource(b, a) {
		return true
	}
	da, db := filepath.Dir(filepath.FromSlash(a)), filepath.Dir(filepath.FromSlash(b))
	if !strings.EqualFold(da, db) {
		return false
	}
	// 同じフォルダのファイルが両方を取り込んでいるか
	for _, h := range e.dirSources(e.Abs(filepath.ToSlash(da))) {
		rel := e.Rel(h)
		if exactFile(rel, a) || exactFile(rel, b) {
			continue
		}
		if e.includesSource(rel, a) && e.includesSource(rel, b) {
			return true
		}
	}
	return false
}

// dirSources は dir の直下の、ソースを取り込みうるファイル（翻訳単位と文法のファイル）。
// 取り込みを読むのは、その中で #include "x.c" を書いているものだけ（sourceIncludes の控え）。
func (e *Engine) dirSources(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range ents {
		if d.IsDir() {
			continue
		}
		p := filepath.Join(dir, d.Name())
		if isUnitFile(p) || search.IsGrammarFile(p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}
