package engine

import (
	"regexp"
	"sort"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 呼び出し元が何を渡しているか（`callers F --arg N`）。「誰がここに NULL を渡すか」
// 「長さに何を渡すか」を、呼び出し元を 1 つずつ読まずに答える。

// ArgCount は渡している式ごとの数。
type ArgCount struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

const argReadLines = 15

// stripCommentsKeepQuotes はコメントだけを空白に置き換え、文字列と文字はそのまま残す。
// 正規表現で先にコメントを消すと、`"http://x"` の // や `"a/*b"` の /* をコメントの
// 始まりと読んで、後ろの引数まで消してしまう。
func stripCommentsKeepQuotes(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	quote := byte(0)
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(text) {
				i++
				b.WriteByte(text[i])
			} else if c == quote || c == '\n' {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(text) && text[i+1] == '*' {
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				break
			}
			// 改行は残して、行の並びを変えない
			b.WriteString(strings.Repeat("\n", strings.Count(text[i:i+2+end], "\n")))
			b.WriteByte(' ')
			i += 2 + end + 1
			continue
		}
		if c == '/' && i+1 < len(text) && text[i+1] == '/' {
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
		}
		b.WriteByte(c)
	}
	return b.String()
}

// callArg は file の line 行から始まる name(...) の呼び出しの n 番目（1 始まり）の引数を返す。
// 呼び出しが複数行にまたがってもよい。読めなければ空。
func callArg(absFile string, line int, name string, n int) string {
	args, ok := callArgs(absFile, line, name)
	if !ok || n < 1 || n > len(args) {
		return ""
	}
	return strings.Join(strings.Fields(args[n-1]), " ")
}

// callArgs は file の line 行から始まる name(...) の呼び出しの引数を並べる。読めなければ false。
// 引数の無い呼び出し name() は 0 個。
func callArgs(absFile string, line int, name string) ([]string, bool) {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return nil, false
	}
	// 文字列と文字の引数（`"name"`、`'x'`）も値として数えるので、元の行からコメントだけを
	// 落として読む（CodeLines は文字列の中身を消す）。括弧と , は引用の外のものだけを数える
	end := line + argReadLines
	if end > len(lines) {
		end = len(lines)
	}
	text := stripCommentsKeepQuotes(strings.Join(lines[line-1:end], "\n"))
	loc := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*\(`).FindStringIndex(text)
	if loc == nil {
		return nil, false
	}
	depth := 0
	var args []string
	var cur strings.Builder
	quote := byte(0)
	for i := loc[1] - 1; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(text) {
				i++
				cur.WriteByte(text[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(', '[', '{':
			depth++
			if depth == 1 {
				continue
			}
		case ')', ']', '}':
			depth--
			if depth == 0 {
				args = append(args, cur.String())
				i = len(text)
				continue
			}
		case ',':
			if depth == 1 {
				args = append(args, cur.String())
				cur.Reset()
				continue
			}
		}
		if depth >= 1 {
			cur.WriteByte(c)
		}
	}
	if depth != 0 {
		return nil, false
	}
	if len(args) == 1 && strings.TrimSpace(args[0]) == "" {
		args = nil
	}
	return args, true
}

// noteArgs は1段目の呼び出し元に n 番目の引数を付け、値ごとの数を返す。
func (e *Engine) noteArgs(ns []CallerNode, name string, n int) []ArgCount {
	counts := map[string]int{}
	var note func(xs []CallerNode, callee string, top bool)
	note = func(xs []CallerNode, callee string, top bool) {
		for i := range xs {
			x := &xs[i]
			switch {
			case x.Through != "":
				x.Arg = callArg(e.Abs(x.File), x.CallLine, strings.TrimPrefix(x.Through, "."), n)
			case top && !x.Table && x.ViaMacro == "" && x.Func != "":
				x.Arg = callArg(e.Abs(x.File), x.CallLine, callee, n)
				// 同じ関数の中のほかの呼び出しも、1 回ずつ数える
				for k := range x.MoreCalls {
					m := &x.MoreCalls[k]
					m.Arg = callArg(e.Abs(x.File), m.CallLine, callee, n)
					if m.Arg != "" {
						counts[m.Arg]++
					}
				}
			}
			if x.Arg != "" {
				counts[x.Arg]++
			}
			// 表の下に付く「表を通して呼ぶ所」は、同じ引数の並びで呼ぶ
			if x.Table {
				note(x.Callers, callee, false)
			}
		}
	}
	note(ns, name, true)
	out := make([]ArgCount, 0, len(counts))
	for v, c := range counts {
		out = append(out, ArgCount{Value: v, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	return out
}
