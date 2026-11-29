package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// writtenBy は呼び出し元の行ごとに引くので、関数形のマクロかどうかを名前ごとに 1 回だけ
// 索引に聞き、後は控えを使う
func TestWrittenByMemoizesFuncLikeDefine(t *testing.T) {
	root := t.TempDir()
	src := "DEFINE_RUN(setup, int)\n{\n\treturn 0;\n}\n"
	if err := os.WriteFile(filepath.Join(root, "a.c"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &Engine{Root: root}
	ctx := context.Background()
	// 索引が無いので、引けば「マクロではない」になる
	if got := e.writtenBy(ctx, "DEFINE_RUN", "a.c", 1); got != "" {
		t.Fatalf("without an index: got %q", got)
	}
	if v, ok := e.funcMacros.Load("DEFINE_RUN"); !ok || v.(bool) {
		t.Fatalf("the answer was not kept: %v %v", v, ok)
	}
	// 控えが答える（索引を引き直さない）
	e.funcMacros.Store("DEFINE_RUN", true)
	if got := e.writtenBy(ctx, "DEFINE_RUN", "a.c", 1); got != "setup" {
		t.Errorf("from the memo: got %q, want setup", got)
	}
}
