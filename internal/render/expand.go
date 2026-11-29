package render

import (
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// Expand はマクロの展開。steps なら外側の展開ごとの文も並べる。
func Expand(r engine.ExpandResult, steps bool) string {
	var b buf
	if r.From != nil {
		b.line("expand %s", loc(r.From.File, r.From.Line))
	}
	b.line("  %s", r.Input)
	if steps {
		for i, s := range r.Steps {
			at := ""
			if s.File != "" {
				at = "  " + loc(s.File, s.Line)
			}
			inner := ""
			if len(s.Inner) > 0 {
				inner = "  (in arguments: " + strings.Join(s.Inner, ", ") + ")"
			}
			b.line("%d. %s%s%s", i+1, s.Macro, at, inner)
			b.line("  %s", s.Text)
		}
	}
	b.line("= %s", r.Final)
	if !steps && len(r.Steps) > 0 {
		var names []string
		seen := map[string]bool{}
		for _, s := range r.Steps {
			if !seen[s.Macro] {
				seen[s.Macro] = true
				names = append(names, s.Macro)
			}
		}
		b.line("  %d expansions; outermost macros: %s (--steps shows each)", r.Macros, strings.Join(names, ", "))
	}
	for _, c := range r.Choices {
		b.line("%s has %d #defines (%s):", c.Name, len(c.Alts), c.Reason)
		for _, a := range c.Alts {
			mark := " "
			if a.Used {
				mark = "*"
			}
			b.line(" %s %s  %s%s", mark, loc(a.File, a.Line), clip(a.Text, 160), cond(a.Cond))
		}
	}
	for _, n := range r.Notes {
		b.line("note: %s", n)
	}
	if r.Stopped != "" {
		b.line("note: %s; the text above is only partly expanded", r.Stopped)
	}
	b.hint(r.Hint)
	return b.String()
}
