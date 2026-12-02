package mcpserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// パスの引数はルートの下に限る。外のパスは、在っても無くても同じ文で断る（在るかどうかを
// 知られないように）。リンクの先が外でも断る。diff_file はふつうのファイルで、上限まで
func TestPathArgumentsStayInsideTheRoot(t *testing.T) {
	cs, root := connect(t)
	call(t, cs, "index", nil)
	outside := filepath.Join(filepath.Dir(root), filepath.Base(root)+"-outside.diff")
	patch := "--- a/a.c\n+++ b/a.c\n@@ -5,1 +5,1 @@\n-    return x;\n+    return x + LIMIT;\n"
	if err := os.WriteFile(outside, []byte("SECRET_LINE\n"+patch), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(outside) })
	rel := "../" + filepath.Base(outside)
	missing := filepath.Join(filepath.Dir(root), "no-such-file.c")
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"read", map[string]any{"file": rel}},
		{"read", map[string]any{"file": outside}},
		{"read", map[string]any{"file": missing}},
		{"read", map[string]any{"file": "sub/../../" + filepath.Base(outside)}},
		{"symbols", map[string]any{"file": rel}},
		{"ifdef", map[string]any{"file": rel, "line": 1}},
		{"impact_diff", map[string]any{"diff_file": rel}},
		{"impact_diff", map[string]any{"diff_file": missing}},
		{"search", map[string]any{"pattern": "SECRET_LINE", "dir": ".."}},
		{"unused", map[string]any{"scope": ".."}},
	}
	for _, c := range cases {
		out := callErr(t, cs, c.tool, c.args)
		if strings.Contains(out, "SECRET_LINE") || !strings.Contains(out, "is outside the root") {
			t.Errorf("%s %v: want an outside-the-root error, got\n%s", c.tool, c.args, out)
		}
	}
	// 中のパスは今までどおり
	if out := call(t, cs, "read", map[string]any{"file": filepath.Join(root, "a.c")}); !strings.Contains(out, "helper") {
		t.Errorf("an absolute path inside the root: %s", out)
	}
	if err := os.WriteFile(filepath.Join(root, "change.diff"), []byte(patch), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := call(t, cs, "impact_diff", map[string]any{"diff_file": "change.diff"}); !strings.Contains(out, "helper") {
		t.Errorf("impact_diff inside the root: %s", out)
	}
	// 大きすぎる差分は読まない
	old := maxDiffSize
	maxDiffSize = 40
	out := callErr(t, cs, "impact_diff", map[string]any{"diff_file": "change.diff"})
	maxDiffSize = old
	if !strings.Contains(out, "too large") {
		t.Errorf("a diff over the cap: %s", out)
	}
	// ディレクトリはふつうのファイルではない
	if err := os.Mkdir(filepath.Join(root, "d.diff"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out := callErr(t, cs, "impact_diff", map[string]any{"diff_file": "d.diff"}); !strings.Contains(out, "not a regular file") {
		t.Errorf("a directory as diff_file: %s", out)
	}
	// 木の中のリンクが外を指す（Windows で権限が無ければ、ディレクトリのジャンクションで）
	name := "link.diff"
	if err := os.Symlink(outside, filepath.Join(root, name)); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		if err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "jd"), filepath.Dir(outside)).Run(); err != nil {
			t.Skipf("no symlink or junction: %v", err)
		}
		t.Cleanup(func() { os.Remove(filepath.Join(root, "jd")) })
		name = "jd/" + filepath.Base(outside)
	}
	for _, c := range []struct {
		tool, arg string
	}{{"read", "file"}, {"impact_diff", "diff_file"}} {
		if out := callErr(t, cs, c.tool, map[string]any{c.arg: name}); strings.Contains(out, "SECRET_LINE") || !strings.Contains(out, "is outside the root") && !strings.Contains(out, "could not be followed") {
			t.Errorf("%s through a link to the outside: %s", c.tool, out)
		}
	}
}
