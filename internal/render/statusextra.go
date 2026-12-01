package render

import (
	"fmt"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// statusExtras は status の、索引の後に変わったソースの行。
func statusExtras(b *buf, s engine.Status) {
	if c := s.Changed; c != nil && c.Count > 0 {
		more := ""
		if c.Count > len(c.Newest) {
			more = ", ..."
		}
		b.line("changed %d source file(s) since indexing, newest first: %s%s", c.Count, strings.Join(c.Newest, ", "), more)
	}
	if c := s.Coverage; c != nil {
		coverage(b, c)
	}
}

// coverage は status --coverage の数え上げ。
func coverage(b *buf, c *engine.Coverage) {
	idx := func(ok bool, n int) string {
		if !ok {
			return "not checked"
		}
		return fmt.Sprintf("%d missing", n)
	}
	b.line("coverage: %d source-like file(s); gtags %s, ctags %s", c.Files, idx(c.Gtags, c.NotGtags), idx(c.Ctags, c.NotCtags))
	row := func(r engine.CoverageRow) string {
		return fmt.Sprintf("    %-14s %5d file(s)  not in gtags %d, not in ctags %d", r.Key, r.Files, r.NotGtags, r.NotCtags)
	}
	if len(c.ByExt) > 0 {
		b.line("  by extension:")
		for _, r := range c.ByExt {
			b.line("%s", row(r))
		}
		b.line("  by top directory:")
		for _, r := range c.ByDir {
			b.line("%s", row(r))
		}
	}
	if len(c.Examples) > 0 {
		b.line("  in neither index, e.g.: %s", strings.Join(c.Examples, ", "))
	}
	for _, h := range c.Hints {
		b.line("- %s", h)
	}
}
