package render

import (
	"sort"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// SignatureImpact は F のシグネチャを変えるときに直す所。
func SignatureImpact(r engine.SigImpactResult) string {
	var b buf
	b.line("changing the signature of %s: %d places", r.Func, r.Total())
	if r.Signature != "" {
		b.line("  %s", r.Signature)
	}
	section := func(title string, xs []engine.SigSite, row func(engine.SigSite) string) {
		if len(xs) == 0 {
			return
		}
		b.line("%s (%d):", title, len(xs))
		for i, x := range xs {
			if i == maxRows {
				b.more(i, len(xs))
				break
			}
			b.line("  %s  %s%s", loc(x.File, x.Line), row(x), cond(x.Cond))
		}
	}
	plain := func(x engine.SigSite) string { return x.Text }
	section("definition", r.Defs, plain)
	section("declarations", r.Decls, plain)
	if len(r.Calls) > 0 {
		var cs []string
		for k, n := range r.ArgCounts {
			cs = append(cs, k+" args x"+strconv.Itoa(n))
		}
		sort.Strings(cs)
		b.line("calls (%d; %s; the definition takes %s):", len(r.Calls), strings.Join(cs, ", "), paramCount(r))
		for i, x := range r.Calls {
			if i == maxRows {
				b.more(i, len(r.Calls))
				break
			}
			args := "?"
			if x.Args >= 0 {
				args = strconv.Itoa(x.Args)
			}
			fn := ""
			if x.Func != "" {
				fn = " [" + x.Func + "]"
			}
			b.line("  %s%s  %s args  %s%s", loc(x.File, x.Line), fn, args, x.Text, cond(x.Cond))
		}
	}
	if len(r.Through) > 0 {
		b.line("calls through the member that holds it (%d; pass the new arguments here too):", len(r.Through))
		for i, x := range r.Through {
			if i == maxRows {
				b.more(i, len(r.Through))
				break
			}
			args := "?"
			if x.Args >= 0 {
				args = strconv.Itoa(x.Args)
			}
			fn := ""
			if x.Func != "" {
				fn = " [" + x.Func + "]"
			}
			b.line("  %s%s  .%s  %s args  %s%s", loc(x.File, x.Line), fn, x.Into[strings.LastIndex(x.Into, ".")+1:], args, x.Text, cond(x.Cond))
		}
	}
	if r.ThroughUnsure > 0 {
		b.line("not counted: %d call(s) through a member of the same name whose receiver type could not be read", r.ThroughUnsure)
	}
	section("stored or passed (the place it goes needs the new type too)", r.Stores, func(x engine.SigSite) string {
		at := ""
		if x.Func != "" {
			at = " [" + x.Func + "]"
		}
		into := ""
		if x.Into != "" {
			into = " into " + x.Into
		}
		return x.How + at + into + "  " + x.Text
	})
	section("function-pointer types with the same signature "+r.Type+" (* = holds "+r.Func+")", r.Pointers, func(x engine.SigSite) string {
		mark := ""
		if x.Holds {
			mark = "* "
		}
		return mark + x.Kind + " " + x.Name + "  " + x.Text
	})
	section("macros", r.Macros, func(x engine.SigSite) string {
		uses := ""
		if x.Uses > 0 {
			uses = " (" + strconv.Itoa(x.Uses) + " uses of " + x.Name + ")"
		}
		return x.Name + ": " + x.How + uses + "  " + x.Text
	})
	b.hint(r.Hint)
	return b.String()
}

func paramCount(r engine.SigImpactResult) string {
	if r.Signature == "" {
		return "?"
	}
	s := strconv.Itoa(r.Params)
	if r.Variadic {
		s += " or more"
	}
	return s
}
