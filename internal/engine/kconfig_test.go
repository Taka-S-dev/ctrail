package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// Kconfig の source の道はツリーの中の文字。root の中に収まる相対の道だけを調べ、欠けて
// いれば答えに出す。絶対の道、../ で外へ出る道、UNC の道は調べもせず、答えにも出さない。
func TestKconfigGapsStayInTree(t *testing.T) {
	root := t.TempDir()
	write := func(rel, s string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(filepath.Dir(root), "outside-kconfig")
	write("Kconfig", strings.Join([]string{
		`source "fs/Kconfig"`,
		`source "lib/Kconfig"`,
		`source "` + filepath.ToSlash(outside) + `"`,
		`source "../escape/Kconfig"`,
		`source "\\server\share\Kconfig"`,
		`source "//server/share/Kconfig"`,
		`rsource "../../up/Kconfig"`,
		"",
	}, "\n"))
	write("lib/Kconfig", "config LIB\n\tbool\n")
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	got := e.kconfigGaps()
	if strings.Join(got, " ") != "fs/Kconfig" {
		t.Errorf("gaps = %q, want only fs/Kconfig", got)
	}
}

func TestTreeRelPath(t *testing.T) {
	root := t.TempDir()
	bad := []string{"/etc/x", `\\server\share\x`, "//server/share/x", `\x`, "../x", "a/../../x", ""}
	if runtime.GOOS == "windows" {
		bad = append(bad, "C:/x", "c:x")
	}
	for _, rel := range bad {
		if p, ok := search.TreeRelPath(root, root, rel); ok {
			t.Errorf("%q resolved to %q; want refused", rel, p)
		}
	}
	if p, ok := search.TreeRelPath(root, root, "fs/Kconfig"); !ok || p != filepath.Join(root, "fs", "Kconfig") {
		t.Errorf("fs/Kconfig: %q %v", p, ok)
	}
}

// Kconfig が、ツリーの外を指すリンクの先のファイルを source しても、調べず答えにも出さない。
func TestKconfigGapsLinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Kconfig"), []byte("source \"ext/Kconfig\"\nsource \"ext/missing/Kconfig\"\nsource \"fs/Kconfig\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if os.Symlink(outside, filepath.Join(root, "ext")) != nil {
		if runtime.GOOS != "windows" || exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "ext"), outside).Run() != nil {
			t.Skip("cannot create directory links here")
		}
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.kconfigGaps(), " "); got != "fs/Kconfig" {
		t.Errorf("gaps = %q, want only fs/Kconfig", got)
	}
}
