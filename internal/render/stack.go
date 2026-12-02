package render

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// Stack はバックトレースの答え。フレームごとに定義を 1 行、その下に外側のフレームから
// 呼ばれているかを 1 行。終わりに、つながらなかった段をまとめる。
func Stack(r engine.StackResult) string {
	var b buf
	order := "innermost first"
	if r.Order == "outermost-first" {
		order = "read callers first, shown innermost first"
	}
	b.line("stack: %d frame(s) (%s, %s); calls seen for %d of %d link(s)", len(r.Frames), r.Format, order, r.Connected, r.Checked)
	width := 0
	for _, f := range r.Frames {
		if n := len(frameName(f)); n > width && n <= 40 {
			width = n
		}
	}
	linkTo := map[int]engine.StackLink{} // 内側のフレーム → それを呼ぶ段
	for _, l := range r.Links {
		linkTo[l.Callee] = l
	}
	var unseen, unknown []string
	for _, f := range r.Frames {
		b.line("#%-2d %-*s  %s", f.N, width, frameName(f), frameDetail(f))
		if l, ok := linkTo[f.N]; ok {
			b.line("      %s", linkText(r, l))
			pair := fmt.Sprintf("#%d %s <- #%d %s", l.Callee, r.Frames[l.Callee].Func, l.Caller, r.Frames[l.Caller].Func)
			switch l.How {
			case "unseen":
				unseen = append(unseen, pair)
			case "unknown":
				unknown = append(unknown, pair)
			}
		}
	}
	if len(unseen) > 0 {
		b.line("not seen (%d): %s", len(unseen), strings.Join(unseen, "; "))
	}
	if len(unknown) > 0 {
		b.line("not checked, a frame outside the tree or unnamed (%d): %s", len(unknown), strings.Join(unknown, "; "))
	}
	if r.Truncated {
		b.line("hint: the stack was long or the search ran out of time; some frames or links were not checked")
	}
	b.hint(r.Hint)
	if r.Next >= 0 && r.Next < len(r.Frames) && r.Frames[r.Next].Def != nil {
		f := r.Frames[r.Next]
		why := "the innermost frame defined in the tree"
		if r.NextSkipped != "" {
			why = "the innermost frame defined in the tree past the error report " + r.NextSkipped
		}
		b.line("next: context %s@%s (%s)", f.Func, f.Def.File, why)
	}
	return b.String()
}

func frameName(f engine.StackFrame) string {
	n := f.Func
	if n == "" {
		n = "??"
	}
	if f.Clone != "" {
		n += "." + f.Clone
	}
	return n
}

func frameDetail(f engine.StackFrame) string {
	var parts []string
	switch {
	case f.Def != nil:
		d := loc(f.Def.File, f.Def.Line)
		if f.Static {
			d += " static"
		}
		parts = append(parts, d)
		switch f.Pick {
		case "file":
			if f.Defs > 1 {
				parts = append(parts, fmt.Sprintf("(1 of %d definitions, picked by the frame's file)", f.Defs))
			}
		case "caller":
			parts = append(parts, fmt.Sprintf("(1 of %d definitions, the one the outer frame calls)", f.Defs))
		case "callee":
			parts = append(parts, fmt.Sprintf("(1 of %d definitions, the one that calls the inner frame)", f.Defs))
		}
	case f.Pick == "ambiguous":
		var cs []string
		for _, c := range f.Candidates {
			cs = append(cs, loc(c.File, c.Line))
		}
		more := ""
		if f.Defs > len(f.Candidates) {
			more = ", ..."
		}
		parts = append(parts, fmt.Sprintf("ambiguous: %d definitions (%s%s); pass the file in the frame or NAME@FILE", f.Defs, strings.Join(cs, ", "), more))
	case f.Note != "":
		parts = append(parts, "("+f.Note+")")
	}
	if f.Line > 0 || f.FramePath != "" {
		where := f.FramePath
		if f.TreeFile != "" {
			where = f.TreeFile
		}
		at := where
		if f.Line > 0 {
			if at == "" {
				at = "line " + strconv.Itoa(f.Line)
			} else {
				at = loc(at, f.Line)
			}
		}
		switch f.LineCheck {
		case "ok":
			parts = append(parts, "frame "+at)
		case "other":
			parts = append(parts, "frame "+at+" is in "+f.LineFunc+", not "+f.Func+" (inlined there, or the source differs from the build)")
		case "outside":
			parts = append(parts, "frame "+at+" is outside any function (the source differs from the build?)")
		case "nofile":
			parts = append(parts, "frame file "+f.FramePath+" is not in the tree")
		default:
			if at != "" {
				parts = append(parts, "frame "+at)
			}
		}
	}
	if f.Module != "" {
		parts = append(parts, "["+f.Module+"]")
	}
	if f.Unreliable {
		parts = append(parts, "? unreliable (left out of the links)")
	}
	return strings.Join(parts, "  ")
}

func linkText(r engine.StackResult, l engine.StackLink) string {
	caller := fmt.Sprintf("#%d %s", l.Caller, r.Frames[l.Caller].Func)
	at := ""
	if l.File != "" && l.Line > 0 {
		at = " at " + loc(l.File, l.Line)
		if l.Text != "" {
			at += "  " + clip(l.Text, 90)
		}
	}
	note := ""
	if l.Note != "" {
		note = "  (" + l.Note + ")"
	}
	switch l.How {
	case "direct":
		return "<- " + caller + ": direct call" + at + note
	case "macro":
		return "<- " + caller + ": through macro " + l.Via + at + note
	case "local":
		return "<- " + caller + ": through local pointer " + l.Via + at + note
	case "pointer":
		u := ""
		if l.Untyped {
			u = " (matched by member name only)"
		}
		return "<- " + caller + ": through pointer " + l.Via + u + at + note
	case "passed":
		return "<- " + caller + ": passes it as a function pointer" + at + note
	case "bridge":
		return "<- " + caller + ": through " + l.Via + " (inlined?)" + at + note
	case "unseen":
		return "<- " + caller + ": NOT SEEN" + at + note
	}
	return "<- " + caller + ": not checked" + note
}
