package search

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// PathLess は rg --sort path と同じ順に並べる。当たりを全部集めて並べた順と、rg にパスの順で
// 読ませて途中で止めた順が食い違うと、--offset のページが抜けたり重なったりする
func TestPathLessMatchesRgSortPath(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	for _, rel := range []string{"a.c", "a/b.c", "a-b.c", "a_b/c.c", "A.c", "b/a/z.c", "b/a.c", "b.c", "ab.c"} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("rg", "--files", "--sort", "path", ".")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	rg := strings.Fields(strings.ReplaceAll(string(out), `\`, "/"))
	ours := append([]string(nil), rg...)
	sort.Slice(ours, func(i, j int) bool { return PathLess(ours[j], ours[i]) }) // 逆に崩してから
	sort.SliceStable(ours, func(i, j int) bool { return PathLess(ours[i], ours[j]) })
	if strings.Join(ours, " ") != strings.Join(rg, " ") {
		t.Errorf("PathLess order differs from rg --sort path:\n ours %v\n   rg %v", ours, rg)
	}
}
