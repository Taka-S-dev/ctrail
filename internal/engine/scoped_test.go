package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// C++ の修飾名は入口で拒まず、最後の名前で引いて囲みで絞る
func TestQualifiedCppNames(t *testing.T) {
	requireIndexers(t)
	e, _ := scenarioTree(t, filepath.Join("testdata", "scenarios", "cpp_qualified"))
	ctx := context.Background()

	d, err := e.Definition(ctx, "ns::foo", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Hits) != 1 || d.Hits[0].File != "lib/ns.cpp" || d.Hits[0].Line != 3 {
		t.Errorf("def ns::foo = %+v, want only lib/ns.cpp:3", d.Hits)
	}
	d, err = e.Definition(ctx, "ns::foo@app/global.cpp", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Hits) != 0 {
		t.Errorf("def ns::foo@app/global.cpp = %+v, want none (NAME@FILE and the scope both apply)", d.Hits)
	}
	d, err = e.Definition(ctx, "operator::+", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(d.Hint, "not an identifier") {
		t.Errorf("def operator::+ hint = %q, want it rejected", d.Hint)
	}

	b, err := e.FuncBody(ctx, BodyOptions{Word: "Widget::draw"})
	if err != nil {
		t.Fatal(err)
	}
	if b.File != "app/widget.cpp" || !strings.Contains(b.Body, "return ns::foo(1);") {
		t.Errorf("body Widget::draw = %s:%d %q", b.File, b.Start, b.Body)
	}

	r, err := e.References(ctx, RefOptions{Word: "ns::foo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Refs) == 0 || !strings.Contains(r.Hint, "not checked") {
		t.Errorf("refs ns::foo = %d refs, hint %q; want the uses of foo and a note that the scope is not checked", len(r.Refs), r.Hint)
	}

	// 呼び出しに ns:: と書いてあるので、グローバルの foo の呼び出し元ではない
	c, err := e.Callers(ctx, "::foo", "", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Callers) != 0 || !strings.Contains(c.Hint, "1 call(s) written with another scope were left out") {
		t.Errorf("callers ::foo = %+v, hint %q; want none, with the left-out call counted", c.Callers, c.Hint)
	}
	if _, err := e.Callers(ctx, "ns::missing", "", "", 1); err == nil {
		t.Error("callers ns::missing: want an error for a scope with no such function")
	}
}
