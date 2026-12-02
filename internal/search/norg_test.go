package search

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// rg が PATH に無いとき: 本文の検索は ErrNoRipgrep で止まり（空の答えにしない）、#include の
// 解決は自分でツリーを歩いて同じ答えを出す
func TestWithoutRipgrep(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("include/lib/a.h", "int a;\n")
	write("src/main.c", "#include <lib/a.h>\nint main(void) { return a; }\n")
	write("src/other.c", "int x;\n")
	t.Setenv("PATH", t.TempDir())

	if _, err := Search(context.Background(), Options{Pattern: "main", Dir: root}); !errors.Is(err, ErrNoRipgrep) {
		t.Errorf("Search without rg: err = %v, want ErrNoRipgrep", err)
	}
	idx, complete := buildHeaderSuffixIndex(context.Background(), root)
	if got, ok := idx.pick("lib/a.h", "src/main.c"); !complete || !ok || got != "include/lib/a.h" {
		t.Errorf("header index without rg: %q %v (complete %v), want include/lib/a.h", got, ok, complete)
	}
	by, err := readIncludeDirectives(context.Background(), root, []string{"*.c"}, "a.h")
	if err != nil {
		t.Fatal(err)
	}
	if len(by) != 1 || len(by[filepath.Join(root, "src", "main.c")]) != 1 {
		t.Errorf("include directives without rg: %v, want only src/main.c with one #include", by)
	}
}
