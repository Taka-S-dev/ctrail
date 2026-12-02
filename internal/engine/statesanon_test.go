package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ctags のメンバーの表は無名の union / struct の中のメンバーを持たない。そのメンバーを
// states --type で頼んでも断らずに答える。本体にも無い名前と、無い型は、そう言う
func TestStatesMemberInAnonymousUnion(t *testing.T) {
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	if _, _, ok := findCtagsBin(); !ok {
		t.Skip("ctags is not installed")
	}
	root := t.TempDir()
	src := `enum { S_IDLE, S_RUN, S_DONE };
struct conn { int id; union { int state; long raw; }; struct { int phase; } sub; };

void step(struct conn *c)
{
	switch (c->state) {
	case S_IDLE:
		c->state = S_RUN;
		break;
	case S_RUN:
		c->state = S_DONE;
		break;
	}
}
`
	if err := os.WriteFile(filepath.Join(root, "conn.c"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := e.Index(ctx, IndexOptions{Gtags: true, Ctags: true}, nil)
	for _, s := range r.Steps {
		if !s.OK {
			t.Fatalf("%s index failed: %s", s.Index, s.Message)
		}
	}
	res, err := e.StatesOf(ctx, "state", "struct conn", "", "")
	if err != nil {
		t.Fatalf("member inside an anonymous union refused: %v", err)
	}
	if res.Summary.Total != 2 {
		t.Errorf("assignments: %+v", res.Summary)
	}
	if _, err := e.StatesOf(ctx, "nosuch", "struct conn", "", ""); err == nil || !strings.Contains(err.Error(), "no member named nosuch") {
		t.Errorf("unknown member: %v", err)
	}
	res, err = e.StatesOf(ctx, "state", "struct nosuchtype", "", "")
	if err != nil || !strings.Contains(res.Hint, "no struct or union named struct nosuchtype") {
		t.Errorf("unknown type: %+v %v", res.Hint, err)
	}
}
