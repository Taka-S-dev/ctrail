package search

import (
	"os"
	"path/filepath"
	"testing"
)

// 戻り値の型が前の行にある定義では、名前の行を返す（gtags と同じ）。
func TestNameLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.c")
	src := "/* c */\nvoid\nheap_insert(int a,\n\t    int b)\n{\n\theap_insert_x();\n}\nstatic int f(void)\n{\n}\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := NameLine(p, 2, "heap_insert"); got != 3 {
		t.Errorf("split definition: got %d, want 3", got)
	}
	if got := NameLine(p, 8, "f"); got != 8 {
		t.Errorf("one-line definition: got %d, want 8", got)
	}
	if got := NameLine(p, 2, "missing"); got != 2 {
		t.Errorf("unknown name: got %d, want 2", got)
	}
}
