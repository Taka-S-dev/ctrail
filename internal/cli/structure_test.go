package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// structRoot は net/tcp の2ファイルが core を使う小さなツリーに gtags の索引を作る。
func structRoot(t *testing.T) string {
	t.Helper()
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	root := t.TempDir()
	files := map[string]string{
		"core/init.c":    "int core_init(void) { return 0; }\nint core_step(void) { return 1; }\n",
		"net/tcp/send.c": "int core_init(void);\nint core_step(void);\nint net_send(void) { return core_init() + core_step(); }\n",
		"net/tcp/recv.c": "int core_step(void);\nint net_recv(void) { return core_step(); }\n",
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
	if err := search.GtagsBuildIndex(context.Background(), root); err != nil {
		t.Fatalf("gtags: %v", err)
	}
	return root
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Main(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestStructureDepthAndFilesFlags(t *testing.T) {
	root := structRoot(t)
	if code, _, errOut := runCLI(t, "--root", root, "structure", "--build"); code != 0 {
		t.Fatalf("build: code=%d stderr=%q", code, errOut)
	}
	code, out, errOut := runCLI(t, "--root", root, "structure", "--depth", "2")
	if code != 0 || !strings.Contains(out, "folded at depth 2") || !strings.Contains(out, "net/tcp>core/init.c:3") {
		t.Errorf("--depth 2: code=%d stderr=%q\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, "--root", root, "structure", "net", "--files")
	if code != 0 || !strings.Contains(out, "file by file") || !strings.Contains(out, "net/tcp/send.c>core:2") {
		t.Errorf("net --files: code=%d stderr=%q\n%s", code, errOut, out)
	}
}

func TestStructureEdgeFlags(t *testing.T) {
	root := structRoot(t)
	// 地図が無いうちは今までどおり --build を案内する
	code, out, _ := runCLI(t, "--root", root, "structure", "--from", "net", "--to", "core", "--depth", "1")
	if code != 0 || !strings.Contains(out, "structure --build") {
		t.Errorf("before build: code=%d\n%s", code, out)
	}
	if code, _, errOut := runCLI(t, "--root", root, "structure", "--build"); code != 0 {
		t.Fatalf("build: code=%d stderr=%q", code, errOut)
	}
	code, out, errOut := runCLI(t, "--root", root, "structure", "--depth", "1", "--from", "net", "--to", "core")
	for _, w := range []string{"edge net>core (depth 1): 2 symbol(s)", "core_step  core/init.c  used by net/tcp/recv.c, net/tcp/send.c", "hint: pass a name to def"} {
		if code != 0 || !strings.Contains(out, w) {
			t.Errorf("edge: code=%d stderr=%q, missing %q in\n%s", code, errOut, w, out)
		}
	}
	// 切ったことは文章でも JSON でも言う
	code, out, _ = runCLI(t, "--root", root, "structure", "--depth", "1", "--from", "net", "--to", "core", "--top", "1")
	if code != 0 || !strings.Contains(out, "1 more symbol(s) not shown (top 1 of 2)") {
		t.Errorf("edge --top 1: code=%d\n%s", code, out)
	}
	code, out, _ = runCLI(t, "--root", root, "--json", "structure", "--depth", "1", "--from", "net", "--to", "core", "--top", "1")
	var r struct {
		Built bool `json:"built"`
		Edge  struct {
			Total     int `json:"total"`
			Truncated int `json:"truncated"`
			Symbols   []struct {
				Name  string   `json:"name"`
				File  string   `json:"file"`
				Users []string `json:"users"`
			} `json:"symbols"`
		} `json:"edge"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != 0 {
		t.Fatalf("json: code=%d err=%v\n%s", code, err, out)
	}
	if !r.Built || r.Edge.Total != 2 || r.Edge.Truncated != 1 || len(r.Edge.Symbols) != 1 || r.Edge.Symbols[0].File != "core/init.c" {
		t.Errorf("json edge = %+v", r)
	}
}

// 組み合わせの誤りは使い方の誤り（2）。索引も地図も要らない
func TestStructureFlagErrors(t *testing.T) {
	root := t.TempDir()
	cases := map[string][]string{
		"give the focus":   {"structure", "--files"},
		"between 0":        {"structure", "--depth", "99"},
		"one or the other": {"structure", "net", "--depth", "2"},
		"needs both":       {"structure", "--from", "net"},
		"one FOCUS only":   {"structure", "net", "core"},
	}
	for want, args := range cases {
		code, _, errOut := runCLI(t, append([]string{"--root", root}, args...)...)
		if code != 2 || !strings.Contains(errOut, want) {
			t.Errorf("%v: code=%d stderr=%q, want 2 and %q", args, code, errOut, want)
		}
	}
}
