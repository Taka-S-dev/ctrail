package cli

import (
	"errors"
	"fmt"
	"strings"
)

// choice は値の決まったフラグ（--kind func）の取れる値。list ならカンマで並べてよい
// （--group value,func）。
type choice struct {
	allowed []string
	list    bool
}

// choiceVar は値の決まったフラグを足す。値は parse で、仕事を始める前に確かめる
// （誤った値で何秒も探してから断らない）。
func (c *call) choiceVar(p *string, name, def, usage string, list bool, allowed ...string) {
	if c.choices == nil {
		c.choices = map[string]choice{}
	}
	c.choices[name] = choice{allowed: allowed, list: list}
	c.fs.StringVar(p, name, def, usage)
}

func (c *call) choiceFlag(name, def, usage string, list bool, allowed ...string) *string {
	p := new(string)
	c.choiceVar(p, name, def, usage, list, allowed...)
	return p
}

// checkChoices は値の決まったフラグの値を確かめる。誤りは使い方の誤り（終了コード 2）。
func (c *call) checkChoices() error {
	for name, ch := range c.choices {
		f := c.fs.Lookup(name)
		if f == nil || f.Value.String() == "" {
			continue
		}
		vals := []string{f.Value.String()}
		if ch.list {
			vals = strings.Split(f.Value.String(), ",")
		}
		for _, v := range vals {
			v = strings.TrimSpace(v)
			if contains(ch.allowed, v) {
				continue
			}
			msg := fmt.Sprintf("--%s takes %s, not %q", name, orList(ch.allowed), v)
			if s := closest(v, ch.allowed); s != "" {
				msg += fmt.Sprintf(" (did you mean %s?)", s)
			}
			return errors.New(msg)
		}
	}
	// グラフの形式と JSON は一緒に出せない。仕事の前に断る
	if f := c.fs.Lookup("format"); f != nil && f.Value.String() != "" && f.Value.String() != "text" && c.asJSON != nil && *c.asJSON {
		return errors.New("--format and --json do not go together: pick one")
	}
	return nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// orList は "a, b or c"。
func orList(xs []string) string {
	if len(xs) == 1 {
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " or " + xs[len(xs)-1]
}

// closest は s に一番近い候補（打ち間違いの「もしかして」）。近いものが無ければ ""。
// 候補が s で始まる（function と func の逆）か、編集距離が短いものを選ぶ。
func closest(s string, cands []string) string {
	best, bestD := "", 0
	ls := strings.ToLower(s)
	for _, c := range cands {
		lc := strings.ToLower(c)
		d := editDistance(ls, lc)
		if min(len(ls), len(lc)) >= 3 && (strings.HasPrefix(ls, lc) || strings.HasPrefix(lc, ls)) {
			d = min(d, 1)
		}
		if limit := max(2, len(lc)/3); d > limit {
			continue
		}
		if best == "" || d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

// editDistance は 2 つの語の編集距離（Levenshtein）。
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}
