package render

import (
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
}
