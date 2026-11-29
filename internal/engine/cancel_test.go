package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// cancelTree は索引の無い小さなツリー（どの問い合わせも rg で探す）。
func cancelTree(t *testing.T) *Engine {
	t.Helper()
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	files := map[string]string{
		"a.h": "int target(void);\n",
		"a.c": "#include \"a.h\"\nint target(void)\n{\n\treturn 0;\n}\n",
		"b.c": "#include \"a.h\"\nvoid run(void)\n{\n\ttarget();\n}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// 問い合わせが中断されたら、空の答えではなく中断として返す。
// 「定義が無い」「参照が無い」「呼ばれていない」と読ませない
func TestQueriesReportCancel(t *testing.T) {
	e := cancelTree(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if r, err := e.Search(ctx, SearchOptions{Pattern: "target", Limit: 10}); !errors.Is(err, context.Canceled) {
		t.Errorf("Search after cancel = %d hits, err %v; want context.Canceled", len(r.Hits), err)
	}
	if r, err := e.Definition(ctx, "target", "", ""); !errors.Is(err, context.Canceled) {
		t.Errorf("Definition after cancel = %d hits, err %v; want context.Canceled", len(r.Hits), err)
	}
	if r, err := e.References(ctx, RefOptions{Word: "target", Limit: 10}); !errors.Is(err, context.Canceled) {
		t.Errorf("References after cancel = %d refs, err %v; want context.Canceled", len(r.Refs), err)
	}
	if r, err := e.Callers(ctx, "target", "", "", 1); !errors.Is(err, context.Canceled) {
		t.Errorf("Callers after cancel = %d callers, err %v; want context.Canceled", len(r.Callers), err)
	}
	if _, err := e.includersOf(ctx, "a.h"); !errors.Is(err, context.Canceled) {
		t.Errorf("includersOf after cancel: err %v; want context.Canceled", err)
	}
}
