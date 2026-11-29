package engine

import (
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 関数の名前は、メンバーの名前・引数の名前としても使われる（postgres の vacuum は
// 関数で、`vacrel->worker_usage.vacuum` のメンバーで、`bool vacuum` の引数でもある）。
// 索引は名前でしか引かないので、そうした行が「呼び出し元」や「関数ポインタへの登録」に
// 混ざる。行の字面で、その名前が関数を指していない出現だけの行を外す。

// typeofWords も、型の語の位置に来ても宣言にならない語（stmtWords の足し）。
var typeofWords = map[string]bool{"typeof": true, "__typeof__": true, "alignof": true, "_Alignof": true}

// dropNameCollisions は、name の出現がどれも「メンバーの名前」（`->name` / `.name`）か、
// 関数の外での別物の宣言（`bool name,` の引数、`T name;` のメンバー）である行を外す。
// 判定はコメント・文字列を落とした行で行い、読めない行は残す。
func dropNameCollisions(sites []search.CallSite, name string) []search.CallSite {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	code := map[string][]string{}
	out := sites[:0:0]
	for _, s := range sites {
		cl, ok := code[s.File]
		if !ok {
			if lines, err := search.CachedLines(s.File); err == nil {
				cl = search.CodeLines(lines)
			}
			code[s.File] = cl
		}
		if s.CallLine < 1 || s.CallLine > len(cl) || !notTheFunction(re, cl[s.CallLine-1], s.Func == "") {
			out = append(out, s)
		}
	}
	return out
}

// notTheFunction は line の中の name の出現がすべて関数を指していないかを返す。
// fileScope は行が関数の外にあること（そこでの `T name,` は引数かメンバーの宣言）。
func notTheFunction(re *regexp.Regexp, line string, fileScope bool) bool {
	if strings.HasPrefix(strings.TrimSpace(line), "#") {
		return false // マクロの本体（`#define X name`）は関数の使用
	}
	locs := re.FindAllStringIndex(line, -1)
	if len(locs) == 0 {
		return false
	}
	for _, l := range locs {
		before := strings.TrimRight(line[:l[0]], " \t")
		after := strings.TrimLeft(line[l[1]:], " \t")
		switch {
		case strings.HasSuffix(before, "->"), strings.HasSuffix(before, ".") && !strings.HasSuffix(before, "..."):
			// メンバーの名前。`.name = f` の指示付き初期化子も、name はメンバーの方
		case fileScope && declaredHere(before, after):
		default:
			return false
		}
	}
	return true
}

// declaredHere は「型の語 name」の形で、name が引数かメンバーとして宣言されているか。
// 直後が `(` なら関数の宣言・定義なので、ここでは宣言とみなさない。
func declaredHere(before, after string) bool {
	if after != "" && !strings.ContainsAny(after[:1], ",;)[:") {
		return false
	}
	b := strings.TrimRight(strings.TrimRight(before, "*"), " \t")
	i := len(b)
	for i > 0 && isIdentByte(b[i-1]) {
		i--
	}
	w := b[i:]
	if w == "" || stmtWords[w] || typeofWords[w] || (w[0] >= '0' && w[0] <= '9') {
		return false
	}
	return true
}
