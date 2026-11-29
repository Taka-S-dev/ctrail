package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

func writeConfig(t *testing.T, root, body string) {
	t.Helper()
	dir := filepath.Join(root, search.StateDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 2 つ目の Engine を作っても、1 つ目の Engine の除外はそのまま効く。
func TestSecondEngineKeepsFirstEngineExcludes(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeConfig(t, a, `{"exclude":["secret/"]}`)
	writeConfig(t, b, `{"exclude":["gen/"]}`)
	ea, err := New(a)
	if err != nil {
		t.Fatal(err)
	}
	if !search.IsExcluded(filepath.Join(ea.Root, "secret", "a.c")) {
		t.Fatal("setup: secret/ not excluded in the first tree")
	}
	eb, err := New(b)
	if err != nil {
		t.Fatal(err)
	}
	if !search.IsExcluded(filepath.Join(ea.Root, "secret", "a.c")) {
		t.Error("creating a second engine removed the first engine's exclusions")
	}
	if search.IsExcluded(filepath.Join(ea.Root, "gen", "a.c")) {
		t.Error("the second engine's exclusions leaked into the first tree")
	}
	if !search.IsExcluded(filepath.Join(eb.Root, "gen", "a.c")) {
		t.Error("the second engine's own exclusions do not apply")
	}
	if got := ea.Status().Exclude; len(got) != 1 || got[0] != "secret/" {
		t.Errorf("first engine status lists excludes %v, want [secret/]", got)
	}
}

// 壊れた config.json は「除外なし」として黙って進めず、エラーにする。
func TestInvalidExcludeConfigIsReported(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, `{"exclude": ["secret/"`)
	_, err := New(root)
	if err == nil || !strings.Contains(err.Error(), "config.json") {
		t.Fatalf("New with broken config.json: err = %v, want an error naming config.json", err)
	}
}
