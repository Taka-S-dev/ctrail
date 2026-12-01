package render

import (
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// ContextMany は context A B C の答え: 名前をつなぐ経路を先に、続けて関数ごとの context。
func ContextMany(r engine.ContextManyResult) string {
	var b buf
	if len(r.Links) > 0 {
		b.line("== how the functions connect")
		for _, l := range r.Links {
			switch {
			case l.Err != "":
				b.line("%s -> %s: not searched (%s)", l.From, l.To, l.Err)
			case l.Path.Found:
				if l.Reversed {
					b.line("(%s does not reach %s; the other way round:)", l.To, l.From)
				}
				b.WriteString(Path(l.Path))
			default:
				b.line("no path between %s and %s in either direction within %d hop(s)", l.From, l.To, l.Path.Hops)
				for _, x := range l.Path.Boundaries {
					b.line("  %s  %s  ->%s(  %s", x.Func, loc(x.File, x.Line), x.Member, clip(x.Text, 90))
				}
			}
		}
	}
	for _, e := range r.Errors {
		b.line("error: %s", e)
	}
	for _, c := range r.Contexts {
		b.line("")
		b.line("== %s", c.Func)
		b.WriteString(strings.TrimRight(Context(c), "\n"))
		b.line("")
	}
	b.hint(r.Hint)
	return b.String()
}
