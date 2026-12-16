package search

import (
	"regexp"
	"strings"
)

// 名前の直後に ( が来ない呼び出し。関数ポインタの配列（`tbl[i](x)`、`c->tbl[i](x)`）と、
// 式を (* ) で囲む古い書き方（`(*tbl[i])(x)`、`(*p->m)(x)`、`(*t[i].m)(x)`）。
// 変数 1 つの `(*fp)(x)` は、宣言と区別するのに囲む関数を見る必要があるので、ここでは拾わない。

const (
	chainSubs = `(?:\s*\[[^\[\]]*(?:\[[^\[\]]*\][^\[\]]*)*\])*`
	chainPart = `[A-Za-z_]\w*` + chainSubs
	chainPat  = chainPart + `(?:\s*(?:->|\.)\s*` + chainPart + `)*`
)

var (
	reChainEnd  = regexp.MustCompile(chainPat + `\s*$`)
	reChainFull = regexp.MustCompile(`^` + chainPat + `$`)
	reLastPart  = regexp.MustCompile(`^(?:(.*?)\s*(?:->|\.)\s*)?([A-Za-z_]\w*)(` + chainSubs + `)$`)
	reLastWord  = regexp.MustCompile(`([A-Za-z_]\w*)$`)
)

// exprCall は式を通した呼び出し 1 つ。
type exprCall struct {
	name      string // 呼んでいる変数かメンバー
	receiver  string // メンバーの持ち主の式（読めなければ空）
	member    bool
	subscript bool // 配列の要素を呼んでいる
}

// exprCallsIn はコードだけの 1 行 l から、式を通した呼び出しを書かれた順に返す。
func exprCallsIn(l string) []exprCall {
	var out []exprCall
	for p := 0; p < len(l); p++ {
		if l[p] != '(' {
			continue
		}
		before := strings.TrimRight(l[:p], " \t")
		switch {
		case strings.HasSuffix(before, "]"):
			loc := reChainEnd.FindStringIndex(before)
			if loc == nil {
				continue
			}
			// `get()->tbl[i](x)` は、持ち主を読めないメンバー
			head := strings.TrimRight(before[:loc[0]], " \t")
			open := strings.HasSuffix(head, "->") || strings.HasSuffix(head, ".")
			if c, ok := splitExprCall(before[loc[0]:], open); ok && c.subscript {
				out = append(out, c)
			}
		case strings.HasSuffix(before, ")"):
			open := matchOpenParen(before)
			if open < 0 {
				continue
			}
			inner := strings.TrimSpace(before[open+1 : len(before)-1])
			if !strings.HasPrefix(inner, "*") {
				continue
			}
			inner = strings.TrimSpace(strings.TrimLeft(inner, "* \t"))
			// 前に型の語か * があれば宣言（`int (*tbl[4])(int)`）。`f(*x)(y)` の形も読まない
			head := strings.TrimRight(before[:open], " \t")
			if w := reLastWord.FindString(head); strings.HasSuffix(head, "*") || w != "" && !ctKeywords[w] {
				continue
			}
			if !reChainFull.MatchString(inner) {
				continue
			}
			if c, ok := splitExprCall(inner, false); ok && (c.member || c.subscript) {
				out = append(out, c)
			}
		}
	}
	return out
}

func splitExprCall(expr string, member bool) (exprCall, bool) {
	m := reLastPart.FindStringSubmatch(strings.TrimSpace(expr))
	if m == nil || ctKeywords[m[2]] || m[2] == "operator" {
		return exprCall{}, false
	}
	return exprCall{
		name:      m[2],
		receiver:  strings.Join(strings.Fields(m[1]), ""),
		member:    member || m[1] != "",
		subscript: m[3] != "",
	}, true
}

// matchOpenParen は s の最後の ) に対応する ( の位置（無ければ -1）。
func matchOpenParen(s string) int {
	depth := 0
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case ')':
			depth++
		case '(':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}
