package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// 索引づくりは、索引ごとに最後の知らせ（Final）を 1 回送り、gtags は読んだファイルを数える。
func TestIndexReportsProgress(t *testing.T) {
	requireIndexers(t)
	dir := t.TempDir()
	for _, n := range []string{"a.c", "b.c"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("int "+n[:1]+"(void){return 0;}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	finals := map[string]IndexProgress{}
	r := e.Index(context.Background(), IndexOptions{Gtags: true, Ctags: true}, func(p IndexProgress) {
		if p.Final {
			if _, dup := finals[p.Index]; dup {
				t.Errorf("%s: two final notices", p.Index)
			}
			finals[p.Index] = p
		}
	})
	for _, s := range r.Steps {
		if !s.OK {
			t.Fatalf("%s failed: %s", s.Index, s.Message)
		}
	}
	if g := finals["gtags"]; g.Phase != "done" || g.Done != 2 {
		t.Errorf("gtags final = %+v, want done with 2 files", g)
	}
	if c := finals["ctags"]; c.Phase != "done" {
		t.Errorf("ctags final = %+v, want done", c)
	}
	if len(r.Steps) != 2 || r.Steps[0].Index != "gtags" || r.Steps[1].Index != "ctags" {
		t.Errorf("steps = %+v, want gtags then ctags", r.Steps)
	}
}
