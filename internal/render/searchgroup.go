package render

import (
	"fmt"
	"strconv"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// SearchGroups は search --group / --files の答え: まとまりごとの当たりの数、多い順。
func SearchGroups(r engine.SearchGroupResult) string {
	var b buf
	if r.Hits == 0 {
		b.line("no match for %q", r.Pattern)
		b.hint(r.Hint)
		return b.String()
	}
	by := map[string]string{"func": "function", "file": "file", "dir": "directory"}[r.By]
	head := fmt.Sprintf("%d hit(s) for %q in %d file(s); %d %s(s)", r.Hits, r.Pattern, r.Files, r.Total, by)
	if len(r.Groups) < r.Total {
		head += fmt.Sprintf(", the %d with the most hits", len(r.Groups))
	}
	b.line("%s", head)
	width := len(strconv.Itoa(r.Groups[0].Count))
	for _, g := range r.Groups {
		row := fmt.Sprintf("  %*d  %s", width, g.Count, g.Key)
		if r.By == "func" && g.File != "" && g.Key[0] != '(' {
			row += "  " + loc(g.File, g.Line)
		}
		if g.Sample != nil {
			at := strconv.Itoa(g.Sample.Line)
			if r.By != "file" {
				at = loc(g.Sample.File, g.Sample.Line)
			}
			row += "  first: " + at + "  " + clip(g.Sample.Text, 80)
		}
		b.line("%s", row)
	}
	if r.Total > len(r.Groups) {
		b.line("  ... %d more %s(s) (raise --limit, or narrow with --dir / --glob)", r.Total-len(r.Groups), by)
	}
	if r.Capped {
		b.line("hint: counting stopped at %d hits; the counts are lower bounds", r.Hits)
	}
	if r.Unscanned > 0 {
		b.line("hint: %d file(s) were not scanned for their functions (too many files); their hits are counted per file as (not scanned)", r.Unscanned)
	}
	b.hint(r.Hint)
	return b.String()
}
