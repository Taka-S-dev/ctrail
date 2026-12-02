package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// 経路が深さの中に無く、探索が辿り尽くさずに深さで止まったなら、--depth を上げるよう言う。
// 辿り尽くしたなら言わない（上げても見つからない）
func TestPathMissSaysRaiseDepth(t *testing.T) {
	var b strings.Builder
	b.WriteString("void f12(void) { }\n")
	for i := 11; i >= 0; i-- {
		fmt.Fprintf(&b, "void f%d(void)\n{\n\tf%d();\n}\n", i, i+1)
	}
	b.WriteString("void lone(void) { }\n")
	e := visTree(t, IndexOptions{Gtags: true, Ctags: true}, map[string]string{"chain.c": b.String()})
	ctx := context.Background()
	r, err := e.Path(ctx, "f0", "f12", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Found || !strings.Contains(r.Hint, "raise --depth") {
		t.Errorf("found=%v hint=%q, want a miss that says to raise --depth", r.Found, r.Hint)
	}
	r, err = e.Path(ctx, "f10", "lone", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Found || strings.Contains(r.Hint, "raise --depth") {
		t.Errorf("found=%v hint=%q, want a miss without depth advice (the search ran out of functions)", r.Found, r.Hint)
	}
}
