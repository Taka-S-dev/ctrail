package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// search --group は一覧の上限の前に、全部の当たりを関数・ファイル・ディレクトリごとに数える
func TestSearchGroups(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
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
	write("net/rx.c", "int g = ERR_X;\nvoid rx(void)\n{\n    err(ERR_A);\n    err(ERR_B);\n}\nvoid tx(void)\n{\n    err(ERR_C);\n}\n")
	write("net/tx.c", "void send(void)\n{\n    err(ERR_D);\n}\n")
	write("app/main.c", "void main_loop(void)\n{\n    err(ERR_E);\n    err(ERR_F);\n    err(ERR_G);\n}\n")
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	got := func(by string, limit int) string {
		t.Helper()
		r, err := e.SearchGroups(ctx, SearchOptions{Pattern: "ERR_"}, by, limit, true)
		if err != nil {
			t.Fatal(err)
		}
		if r.Hits != 8 || r.Files != 3 {
			t.Errorf("%s: hits=%d files=%d, want 8 and 3", by, r.Hits, r.Files)
		}
		var xs []string
		for _, g := range r.Groups {
			xs = append(xs, g.Key+":"+strconv.Itoa(g.Count))
		}
		// 同じ数のまとまりの順は rg がファイルを返す順なので、比べるときは並べる
		sort.Strings(xs)
		return strings.Join(xs, " ") + " total=" + strconv.Itoa(r.Total)
	}
	if g := got("func", 0); g != "(file scope) net/rx.c:1 main_loop:3 rx:2 send:1 tx:1 total=5" {
		t.Errorf("by func: %s", g)
	}
	if g := got("file", 2); g != "app/main.c:3 net/rx.c:4 total=3" {
		t.Errorf("by file, limit 2: %s", g)
	}
	if g := got("dir", 0); g != "app/:3 net/:5 total=2" {
		t.Errorf("by dir: %s", g)
	}
	if _, err := e.SearchGroups(ctx, SearchOptions{Pattern: "ERR_"}, "line", 0, true); err == nil {
		t.Error("group=line should be refused")
	}
}
