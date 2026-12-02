package render

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// search の行は --limit で決まる（--limit 0 なら全部）。文章でさらに 160 行で切らない
func TestSearchPrintsEveryHitItWasGiven(t *testing.T) {
	r := engine.SearchResult{Pattern: "x"}
	for i := 0; i < 300; i++ {
		r.Hits = append(r.Hits, engine.Hit{File: "a.c", Line: i + 1, Text: "x"})
	}
	out := Search(r)
	if !strings.Contains(out, "a.c:300") || strings.Contains(out, "more") {
		t.Errorf("want all 300 hits, got the tail %q", out[len(out)-200:])
	}
}

// refs の見出しは、上限で止めて全部を数えていないとき、見せた数を全部の数と言わない
func TestRefsHeaderSaysTheTotalWasNotCounted(t *testing.T) {
	r := engine.RefResult{Word: "MaxBackends", Engine: "gtags", Truncated: true}
	for i := 0; i < 3; i++ {
		r.Refs = append(r.Refs, engine.Ref{File: "a.c", Line: i + 1, Text: fmt.Sprint("use ", i)})
	}
	if out := References(r); !strings.HasPrefix(out, "refs of MaxBackends (gtags): 3 shown; more exist (the total was not counted)\n") {
		t.Errorf("got %q", strings.SplitN(out, "\n", 2)[0])
	}
}
