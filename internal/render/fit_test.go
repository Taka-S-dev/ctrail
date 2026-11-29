package render

import (
	"strings"
	"testing"
)

func TestFitKeepsHintsAndSaysWhatWasCut(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString("  row of output that is about forty chars\n")
	}
	b.WriteString("hint: narrow it\nwarning: the index is stale\n")
	got := Fit(b.String(), 2000)
	if len(got) > 2000 {
		t.Fatalf("want at most 2000 chars, got %d", len(got))
	}
	if !strings.Contains(got, "output cut at 2000 characters") || !strings.HasSuffix(got, "hint: narrow it\nwarning: the index is stale\n") {
		t.Errorf("want the cut noted and the hint and warning kept, got the tail %q", got[len(got)-200:])
	}
	if Fit("short\n", 2000) != "short\n" || Fit(b.String(), 0) != b.String() {
		t.Error("want short text and a zero limit left alone")
	}
}
