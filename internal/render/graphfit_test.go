package render

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// グラフは辺と節点を単位に落とし、根に近い所を残して、描ける形のまま上限に収める
func TestFitGraphKeepsTheNearestEdges(t *testing.T) {
	r := engine.CallersResult{Word: "target", Depth: 2}
	for i := 0; i < 40; i++ {
		n := engine.CallerNode{Func: "direct" + string(rune('A'+i%26)) + strings.Repeat("x", i), File: "src/a.c", Line: i + 1}
		for j := 0; j < 10; j++ {
			n.Callers = append(n.Callers, engine.CallerNode{Func: "far" + strings.Repeat("y", i*10+j), File: "src/b.c", Line: j + 1})
		}
		r.Callers = append(r.Callers, n)
	}
	for _, f := range GraphFormats {
		full := CallersGraph(r, f)
		got := FitGraph(full, f, 3000)
		if n := utf8.RuneCountInString(got); n > 3000 {
			t.Fatalf("%s: got %d characters, want <= 3000", f, n)
		}
		if !strings.Contains(got, "cut at 3000 characters") {
			t.Errorf("%s: want the cut said in a comment:\n%s", f, got)
		}
		if strings.Contains(got, "fary") {
			t.Errorf("%s: a far caller was kept before all the near ones fit:\n%s", f, got)
		}
		if !strings.Contains(got, "directA") {
			t.Errorf("%s: want the nearest callers kept:\n%s", f, got)
		}
		switch f {
		case "dot":
			if !strings.Contains(got, "\n}\n") {
				t.Errorf("dot: the closing brace was lost:\n%s", got)
			}
			// 残した辺の端の節点は、どれも書いてある
			for _, l := range strings.Split(got, "\n") {
				if m := reDotEdge.FindStringSubmatch(l); m != nil {
					for _, id := range m[1:3] {
						if !strings.Contains(got, "\n  "+id+" [label=") {
							t.Errorf("dot: edge to %s kept without its node", id)
						}
					}
				}
			}
		case "mermaid":
			if !strings.HasPrefix(got, "---\n") || !strings.Contains(got, "flowchart LR\n") {
				t.Errorf("mermaid: the header was lost:\n%s", got)
			}
		}
		if FitGraph(full, f, 0) != full {
			t.Errorf("%s: no limit must leave the graph alone", f)
		}
	}
}
