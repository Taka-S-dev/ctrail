package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// search の当たりはパスと行の順に並び、--offset のページは抜けも重なりもなく全部をつなぐ。
// rg は複数のスレッドで読むので、並べないとページが呼ぶたびに変わる
func TestSearchPagesAreStable(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	var want []string
	for d := 0; d < 6; d++ {
		for f := 0; f < 8; f++ {
			rel := fmt.Sprintf("d%d/f%d.c", d, f)
			p := filepath.Join(root, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			for i := 1; i <= 3; i++ {
				fmt.Fprintf(&b, "int x%d = MARKER;\n", i)
				want = append(want, fmt.Sprintf("%s:%d", rel, i))
			}
			if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	pages := func() []string {
		var got []string
		for off := 0; ; off += 7 {
			r, err := e.Search(context.Background(), SearchOptions{Pattern: "MARKER", Limit: 7, Offset: off})
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range r.Hits {
				got = append(got, fmt.Sprintf("%s:%d", h.File, h.Line))
			}
			if !r.HasMore {
				return got
			}
		}
	}
	for run := 0; run < 3; run++ {
		if got := strings.Join(pages(), " "); got != strings.Join(want, " ") {
			t.Fatalf("run %d: pages do not join into the sorted hits:\n got %s\nwant %s", run, got, strings.Join(want, " "))
		}
	}
}

// 当たりが searchSortCap より多くても、ページは前から見た順のまま（全部を集める rg と
// パスの順に読む rg のどちらの答えを使っても同じ）
func TestSearchPagesAreStableOverCap(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	var want []string
	for f := 0; f < 30; f++ {
		rel := fmt.Sprintf("d%d/f%02d.c", f%3, f)
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for i := 1; i <= 80; i++ {
			fmt.Fprintf(&b, "int x%d = MARKER;\n", i)
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for d := 0; d < 3; d++ {
		for f := d; f < 30; f += 3 {
			for i := 1; i <= 80; i++ {
				want = append(want, fmt.Sprintf("d%d/f%02d.c:%d", d, f, i))
			}
		}
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, off := range []int{0, 7, 1995, 2390} {
		for run := 0; run < 3; run++ {
			r, err := e.Search(context.Background(), SearchOptions{Pattern: "MARKER", Limit: 7, Offset: off})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, h := range r.Hits {
				got = append(got, fmt.Sprintf("%s:%d", h.File, h.Line))
			}
			if g, w := strings.Join(got, " "), strings.Join(want[off:off+7], " "); g != w {
				t.Fatalf("offset %d run %d:\n got %s\nwant %s", off, run, g, w)
			}
		}
	}
}
