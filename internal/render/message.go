package render

import (
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// messageKinds は使い方の見出し。画面やログに出す所へ近い順。
var messageKinds = []struct{ kind, title string }{
	{"passed", "passed to a call"},
	{"set", "set"},
	{"returned", "returned"},
	{"compared", "compared"},
	{"table", "in a table"},
	{"other", "other uses"},
}

// Message は番号の値・文・使う所。
func Message(r engine.MessageResult) string {
	var b buf
	head := r.Name
	if r.Value != "" {
		head += " = " + r.Value
		if r.Hex != "" {
			head += " (" + r.Hex + ")"
		}
	}
	if r.Def != nil {
		head += "  defined at " + loc(r.Def.File, r.Def.Line)
	}
	b.line("%s", head)
	if len(r.Texts) > 0 {
		b.line("text:")
		for _, t := range r.Texts {
			b.line("  %s", messageText(t))
		}
	}
	for _, near := range []bool{false, true} {
		title := "text reached through a table row:"
		if near {
			title = "text IDs on the lines after a check (near in the source, not traced):"
		}
		first := true
		for _, l := range r.Links {
			if l.Near != near {
				continue
			}
			if first {
				b.line("%s", title)
				first = false
			}
			b.line("  %s  %s", loc(l.File, l.Line), clip(l.Text, 120))
			for _, s := range l.Literals {
				b.line("    \"%s\"", s)
			}
			for _, t := range l.Texts {
				b.line("    %s: %s", l.Name, messageText(t))
			}
		}
	}
	for _, k := range messageKinds {
		var rows []engine.MessageUse
		for _, u := range r.Uses {
			if u.Kind == k.kind {
				rows = append(rows, u)
			}
		}
		if len(rows) == 0 {
			continue
		}
		b.line("%s: %d", k.title, len(rows))
		for _, u := range rows {
			in := ""
			if u.Func != "" {
				in = " [" + u.Func + "]"
			}
			to := ""
			if u.To != "" {
				to = " -> " + u.To
			}
			when := ""
			if len(u.When) > 0 {
				when = "  [when " + strings.Join(u.When, " && ") + "]"
			}
			b.line("  %s%s%s  %s%s", loc(u.File, u.Line), in, to, clip(u.Text, 120), when)
		}
	}
	if r.Truncated {
		of := ""
		if r.Total > 0 {
			of = " of " + strconv.Itoa(r.Total)
		}
		b.line("... first %d%s use(s) read; --limit N reads more", len(r.Uses), of)
	}
	var funcs []string
	for _, u := range r.Uses {
		if u.Kind == "returned" && u.Func != "" && len(funcs) < 1 {
			funcs = append(funcs, u.Func)
		}
	}
	if len(funcs) > 0 {
		b.line("next: `callers %s` shows who receives the returned value", funcs[0])
	}
	if r.Hint != "" {
		b.line("hint: %s", r.Hint)
	}
	return b.String()
}

func messageText(t engine.MessageText) string {
	s := "\"" + t.Text + "\"  " + loc(t.File, t.Line)
	var notes []string
	if t.Lang != "" {
		notes = append(notes, t.Lang)
	}
	if t.ByValue {
		notes = append(notes, "matched by the number; check that the file uses the same header")
	}
	if len(notes) > 0 {
		s += "  (" + strings.Join(notes, "; ") + ")"
	}
	return s
}
