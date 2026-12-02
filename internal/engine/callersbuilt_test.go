package engine

import (
	"context"
	"testing"
)

// --only-built で行が全部切れたとき、索引に定義の無い名前（ツリーの外の関数）でも
// 「その名前は無い」とは言わず、切れた行の数を残す
func TestCallersOnlyBuiltAllCompiledOut(t *testing.T) {
	e := visTree(t, IndexOptions{Gtags: true, Ctags: true}, map[string]string{
		"drv/use.c": "int ext_qcmd(int x);\n#ifdef CONFIG_DRV\nint use_q(void)\n{\n\treturn ext_qcmd(1);\n}\n#endif\n",
	})
	ctx, err := e.WithProfile(context.Background(), ProfileSpec{OnlyBuilt: true, NoDefault: true, Undefs: []string{"CONFIG_DRV"}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Callers(ctx, "ext_qcmd", "", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Callers) != 0 || r.CompiledOut == 0 {
		t.Fatalf("callers=%d compiled out=%d, want every row compiled out", len(r.Callers), r.CompiledOut)
	}
	if r.Unknown {
		t.Errorf("answered unknown name (hint %q), though %d row(s) were compiled out", r.Hint, r.CompiledOut)
	}
}
