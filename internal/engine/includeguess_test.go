package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// 同じ名前のヘッダーが 2 つあるとき、近い方を選ぶのは推測で、ビルドの -I の順では
// 遠い方のこともある。どちらの向きでも推測だと印を付け、選ばなかった候補を示す。
// 1 つしか無いヘッダーには印を付けない。
func TestIncludesMarkNearestHeaderAsGuess(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg not installed")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"src/config.h":    "#define WHERE 1\n",
		"vendor/config.h": "#define WHERE 2\n",
		"src/only.h":      "int only;\n",
		"src/a.c":         "#include <config.h>\n#include \"only.h\"\nint a;\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []IncludeGuess{{From: "src/a.c", To: "src/config.h", Others: []string{"vendor/config.h"}}}

	fwd, err := e.Includes(context.Background(), "src/a.c", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fwd.Guessed, want) {
		t.Errorf("includes guessed = %+v, want %+v (levels %+v)", fwd.Guessed, want, fwd.Levels)
	}

	rev, err := e.Includers(context.Background(), "src/config.h", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rev.Guessed, want) {
		t.Errorf("includers guessed = %+v, want %+v (levels %+v)", rev.Guessed, want, rev.Levels)
	}

	only, err := e.Includers(context.Background(), "src/only.h", 1)
	if err != nil {
		t.Fatal(err)
	}
	if only.Total != 1 || len(only.Guessed) != 0 {
		t.Errorf("unique header: total=%d guessed=%+v, want 1 includer and no guess", only.Total, only.Guessed)
	}
}
