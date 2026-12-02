package engine

import (
	"context"
	"testing"
)

// 索引のどこにも無い名前でも、索引が読まないファイル（.inc）で呼んでいれば、探さずに
// 「その名前は無い」とは答えない
func TestCallersAbsentNameSeenOutsideIndex(t *testing.T) {
	e := visTree(t, IndexOptions{Gtags: true, Ctags: true}, map[string]string{
		"main.c":        "void main_fn(void) { }\n",
		"gen/calls.inc": "void inc_user(void)\n{\n\tonly_in_inc();\n}\n",
	})
	ctx := context.Background()
	r, err := e.Callers(ctx, "only_in_inc", "", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Unknown && len(r.Callers) == 0 && e.absentName(ctx, "only_in_inc") {
		t.Errorf("answered unknown without searching (hint %q); gen/calls.inc calls it", r.Hint)
	}
	if !e.absentName(ctx, "no_such_name_anywhere") {
		t.Error("a name that is nowhere in the tree should still be answered from the index")
	}
}
