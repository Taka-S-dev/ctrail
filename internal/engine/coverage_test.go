package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// status --coverage は索引に入らないソースらしいファイル（.pgc など）を拡張子ごとに数える
func TestIndexCoverage(t *testing.T) {
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	if _, universal, ok := findCtagsBin(); !ok || !universal {
		t.Skip("Universal Ctags is not installed")
	}
	root := t.TempDir()
	for rel, body := range map[string]string{
		"src/a.c":         "int f(void) { return 1; }\n",
		"src/a.h":         "int f(void);\n",
		"ecpg/q.pgc":      "int g(void) { return f(); }\n",
		"ecpg/r.pgc":      "int h(void) { return f(); }\n",
		"notes/readme.md": "not source\n",
	} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range e.Index(context.Background(), IndexOptions{Gtags: true, Ctags: true}, nil).Steps {
		if !s.OK {
			t.Fatalf("%s index failed: %s", s.Index, s.Message)
		}
	}
	c := e.IndexCoverage(context.Background())
	if c.Files != 4 || !c.Gtags || !c.Ctags || c.NotGtags != 2 || c.NotCtags != 2 {
		t.Fatalf("coverage = %+v", c)
	}
	if len(c.ByExt) != 1 || c.ByExt[0].Key != ".pgc" || c.ByExt[0].Files != 2 {
		t.Errorf("by ext = %+v", c.ByExt)
	}
	if len(c.ByDir) != 1 || c.ByDir[0].Key != "ecpg/" {
		t.Errorf("by dir = %+v", c.ByDir)
	}
	if len(c.Hints) == 0 || !strings.Contains(strings.Join(c.Hints, " "), "--map-C=+.pgc") {
		t.Errorf("hints = %v", c.Hints)
	}
}
