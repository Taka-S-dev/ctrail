package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// staleRoot は、索引（GTAGS）がソースより古い root を作る。
func staleRoot(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte("int x(void){return 0;}\nint y(void){return x();}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx := filepath.Join(dir, "GTAGS")
	if err := os.WriteFile(idx, []byte("index"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(idx, old, old); err != nil {
		t.Fatal(err)
	}
	return dir
}

// グラフの答えでも索引の注意を落とさず、グラフのコメント行にする（素の行は描けなくする）
func TestGraphOutputKeepsStaleWarningAsComment(t *testing.T) {
	dir := staleRoot(t)
	for format, mark := range map[string]string{"dot": "// ", "mermaid": "%% "} {
		var out, errOut bytes.Buffer
		if code := Main([]string{"--root", dir, "callers", "x", "--format", format}, &out, &errOut); code != 0 {
			t.Fatalf("%s: code=%d stderr=%q", format, code, errOut.String())
		}
		found := false
		for _, l := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(l, "warning:") {
				t.Errorf("%s: a bare warning line breaks the graph:\n%s", format, out.String())
			}
			if strings.HasPrefix(l, mark+"warning:") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: want the stale warning as a %q comment, got:\n%s", format, mark, out.String())
		}
	}
}

// JSON の答えは、注意を本体の "warnings" にも入れる（stderr だけでは JSON を読む側に届かない）
func TestJSONOutputCarriesStaleWarning(t *testing.T) {
	dir := staleRoot(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"--root", dir, "--json", "callers", "x"}, &out, &errOut); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut.String())
	}
	var v struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatalf("want one JSON value, got %q: %v", out.String(), err)
	}
	if len(v.Warnings) != 1 || !strings.HasPrefix(v.Warnings[0], "warning:") {
		t.Errorf("want the stale warning in \"warnings\", got %q", out.String())
	}
	if !strings.Contains(errOut.String(), "warning:") {
		t.Errorf("want the warning kept on stderr too, got %q", errOut.String())
	}
}

// --max-chars は注意も合わせた全部の文字数。小さすぎる値は使い方の誤り
func TestMaxCharsCoversWarningOrIsRejected(t *testing.T) {
	dir := staleRoot(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"--root", dir, "--max-chars", "10", "callers", "x"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "at least 300") {
		t.Errorf("--max-chars 10: code=%d stderr=%q", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := Main([]string{"--root", dir, "read", "a.c", "--max-chars", "10"}, &out, &errOut); code != 2 {
		t.Errorf("--max-chars 10 after the command: code=%d stderr=%q", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := Main([]string{"--root", dir, "--max-chars", "300", "callers", "x"}, &out, &errOut); code != 0 {
		t.Fatalf("--max-chars 300: code=%d stderr=%q", code, errOut.String())
	}
	if n := len([]rune(out.String())); n > 300 || !strings.Contains(out.String(), "warning:") {
		t.Errorf("--max-chars 300 printed %d characters:\n%s", n, out.String())
	}
}

// 注意の分を引いた予算で JSON を切っても、知らせには利用者の --max-chars を書く
func TestJSONCutReportsTheGivenLimit(t *testing.T) {
	dir := staleRoot(t)
	var b strings.Builder
	b.WriteString("int x(void){return 0;}\n")
	for i := 0; i < 60; i++ {
		b.WriteString("int y" + strconv.Itoa(i) + "(void){return x();}\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Main([]string{"--root", dir, "--json", "--max-chars", "600", "callers", "x"}, &out, &errOut); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut.String())
	}
	var v struct {
		Cut struct {
			Max int `json:"max_chars"`
		} `json:"output_cut"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatalf("want one JSON value, got %q: %v", out.String(), err)
	}
	if len(v.Warnings) == 0 || v.Cut.Max != 600 {
		t.Errorf("want a warning and output_cut.max_chars 600, got %s", out.String())
	}
}
