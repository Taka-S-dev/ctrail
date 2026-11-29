package engine

import (
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// refs --receiver: メンバーの参照のうち、受け手の式（`MyProc->lwWaiting` の MyProc）が
// 指定に合うものだけを残す。型で絞る（--type）と、同じ型の別の変数（`waiter->lwWaiting`）も
// 残るので、「この変数を通した使用だけ」を見たいときに使う。比べるのは書かれた式の文字
// そのもの（空白を落とし、`.` と `->` は区別しない）。末尾の `*` は前方一致。

// normReceiver は受け手の式を比べる形にする（空白を落とし、`->` を `.` にし、
// 全体を包む括弧と先頭の & と * を外す。`(*p).x` は `p->x` と同じ）。
func normReceiver(s string) string {
	s = strings.Join(strings.Fields(s), "")
	s = strings.ReplaceAll(s, "->", ".")
	for {
		t := strings.TrimLeft(s, "&*")
		if strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")") && unwrapParens(t) != t {
			t = unwrapParens(t)
		}
		if t == s {
			return s
		}
		s = t
	}
}

// receiverMatcher は --receiver の指定。
type receiverMatcher struct {
	want   string
	prefix bool
}

func newReceiverMatcher(expr string) receiverMatcher {
	expr = strings.TrimSpace(expr)
	m := receiverMatcher{}
	if strings.HasSuffix(expr, "*") {
		m.prefix = true
		expr = strings.TrimSuffix(expr, "*")
	}
	m.want = normReceiver(expr)
	return m
}

func (m receiverMatcher) match(recv string) bool {
	r := normReceiver(recv)
	if m.prefix {
		return strings.HasPrefix(r, m.want)
	}
	return r == m.want
}

// receiversOf は code の行で member をメンバーとして使っている所の、受け手の式を全部返す
// （`a->b[i].c->member` なら `a->b[i].c`）。
func receiversOf(code, member string) []string {
	re := regexp.MustCompile(`(->|\.)\s*` + regexp.QuoteMeta(member) + `\b`)
	var out []string
	for _, loc := range re.FindAllStringIndex(code, -1) {
		if r := receiverBefore(code, loc[0]); r != "" {
			out = append(out, r)
		}
	}
	return out
}

// receiverBefore は code の end の手前にある、メンバーの受け手の式を返す。名前、`->`、`.`、
// 対になった [] と () を後ろから読む（`(*p)`、`arr[i]`、`get(x)->`）。
func receiverBefore(code string, end int) string {
	skip := func(i int) int {
		for i > 0 && (code[i-1] == ' ' || code[i-1] == '\t') {
			i--
		}
		return i
	}
	i := skip(end)
	for i > 0 {
		c := code[i-1]
		switch {
		case c == ']' || c == ')':
			open := byte('[')
			if c == ')' {
				open = '('
			}
			depth, j := 0, i-1
			for ; j >= 0; j-- {
				if code[j] == c {
					depth++
				} else if code[j] == open {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if j < 0 {
				return strings.TrimSpace(code[i:end])
			}
			i = j
			// 括弧のすぐ前の名前（`arr[i]` の arr、`get(x)` の get）も式の一部
			if i > 0 && isIdentByte(code[i-1]) {
				continue
			}
		case isIdentByte(c):
			k := i
			for k > 0 && isIdentByte(code[k-1]) {
				k--
			}
			if cKeyword[code[k:i]] {
				return strings.TrimSpace(code[i:end])
			}
			i = k
		default:
			return strings.TrimSpace(code[i:end])
		}
		// 前に `->` か `.` が続いていれば、その前も受け手
		k := skip(i)
		switch {
		case k >= 2 && code[k-2:k] == "->":
			i = skip(k - 2)
		case k >= 1 && code[k-1] == '.':
			i = skip(k - 1)
		default:
			return strings.TrimSpace(code[i:end])
		}
	}
	return strings.TrimSpace(code[i:end])
}

// keepReceiver は refs のうち、member の受け手が m に合う行だけを残す。
func (e *Engine) keepReceiver(refs []search.Reference, member string, m receiverMatcher) []search.Reference {
	out := refs[:0:0]
	for _, r := range refs {
		code := e.codeLine(r.File, r.Line, r.Text)
		for _, recv := range receiversOf(code, member) {
			if m.match(recv) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}
