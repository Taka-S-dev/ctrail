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
