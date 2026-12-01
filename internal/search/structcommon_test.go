package search

import (
	"os"
	"path/filepath"
	"testing"
)

// 1 つしか定義の無い短い名前の関数でも、使う側がローカル変数として書いているだけなら
// 参照に数えない。呼んでいるなら残す。
func TestDropLocalNames(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"lib/tests/printf.c": "void addr(int k)\n{\n}\n\nvoid kfree2(void *p)\n{\n}\n",
		"mm/a.c":             "void a(void)\n{\n\tunsigned long addr = 0;\n\tkfree2(&addr);\n}\n",
		"mm/b.c":             "void b(void)\n{\n\tlong addr;\n\taddr = 1;\n\tkfree2(0);\n}\n",
		"mm/c.c":             "void c(void)\n{\n\tint addr = 2;\n\tkfree2(0);\n}\n",
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tb := &structTables{edges: map[structPair]*structFileEdge{}}
	for _, src := range []string{"mm/a.c", "mm/b.c", "mm/c.c"} {
		tb.edges[structPair{src: src, def: "lib/tests/printf.c"}] = &structFileEdge{count: 2, syms: []string{"addr", "kfree2"}}
	}
	tb.dropLocalNames(root)
	if len(tb.localNames) != 1 || tb.localNames[0] != "addr" || tb.localRefs != 3 {
		t.Fatalf("dropped %v (%d refs), want addr (3 refs)", tb.localNames, tb.localRefs)
	}
	for p, e := range tb.edges {
		if e.count != 1 || len(e.syms) != 1 || e.syms[0] != "kfree2" {
			t.Errorf("%v: %+v", p, e)
		}
	}
}
