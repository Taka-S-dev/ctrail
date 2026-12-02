package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 端末で打つ相対パスは、今いるフォルダがルートの中なら、まずそこから読む。`.` はそのフォルダ。
// 今いるフォルダに無ければ、ルートから読む（答えのパスを渡し返せる）
func TestRelativePathsFromTheCurrentFolder(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"src/mmgr/mcxt.c", "src/mmgr/aset.c", "aset.c", ".ctrail/x"} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("int x;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, errb bytes.Buffer
	run := func(wd string, args ...string) string {
		t.Helper()
		getwd = func() (string, error) { return filepath.Join(root, filepath.FromSlash(wd)), nil }
		defer func() { getwd = os.Getwd }()
		out.Reset()
		errb.Reset()
		if rc := Main(append([]string{"--root", root}, args...), &out, &errb); rc != 0 {
			t.Fatalf("%v from %s: rc=%d %s", args, wd, rc, errb.String())
		}
		return out.String()
	}
	if got := run("src/mmgr", "read", "mcxt.c:1"); !strings.HasPrefix(got, "src/mmgr/mcxt.c ") {
		t.Errorf("read mcxt.c:1 from src/mmgr: %q", got)
	}
	// 答えに出たルートからのパスも、そのまま読める
	if got := run("src/mmgr", "read", "src/mmgr/mcxt.c:1"); !strings.HasPrefix(got, "src/mmgr/mcxt.c ") {
		t.Errorf("read src/mmgr/mcxt.c:1 from src/mmgr: %q", got)
	}
	// 両方にあれば今いるフォルダのほうを取り、そう言う
	if got := run("src/mmgr", "read", "aset.c:1"); !strings.HasPrefix(got, "src/mmgr/aset.c ") || !strings.Contains(errb.String(), "current folder") {
		t.Errorf("read aset.c:1 from src/mmgr: %q, stderr %q", got, errb.String())
	}
	if got := run("", "read", "aset.c:1"); !strings.HasPrefix(got, "aset.c ") || errb.Len() != 0 {
		t.Errorf("read aset.c:1 from the root: %q, stderr %q", got, errb.String())
	}
	if got := run("src/mmgr", "unused", "."); !strings.Contains(got, "in src/mmgr:") {
		t.Errorf("unused . from src/mmgr: %q", got)
	}
}
