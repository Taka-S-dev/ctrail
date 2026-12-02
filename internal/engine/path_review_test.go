package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

func TestPathKeysFunctionsByFile(t *testing.T) {
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	if _, _, ok := findCtagsBin(); !ok {
		t.Skip("ctags is not installed")
	}
	e, _ := scenarioTree(t, filepath.Join("testdata", "scenarios", "path_static_name"))
	ctx := context.Background()
	// a.c の static helper を見た後でも、b.c の helper を通る 3 段の経路が深さ 3 で見つかる
	r, err := e.pathSearch(ctx, newPathState(), "from", "to", 3, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Found || r.Hops != 3 {
		t.Errorf("from -> to within depth 3: found=%v hops=%d path=%+v", r.Found, r.Hops, r.Path)
	}
	// 直接の呼び出しだけの 5 段は、深くして見つけても「関数ポインタを通した」と言わない
	p, err := e.Path(ctx, "f1", "f6", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Found || p.ViaPointers {
		t.Errorf("f1 -> f6: found=%v via pointers=%v hint=%q", p.Found, p.ViaPointers, p.Hint)
	}
	// impact --limit は、1 段目（直接使う関数が 12）でも上限で切り、切ったことを言う
	im, err := e.Impact(ctx, ImpactOptions{Word: "to", Depth: 3, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if im.Total > 5 || !im.Truncated {
		t.Errorf("impact to --limit 5: total=%d truncated=%v", im.Total, im.Truncated)
	}
}

// 始まりの関数の定義が無ければ探さず、「全部探した」とは言わずに定義が無いと言う。
// 探したときは、どこまで探したか（関数の数、段の数、時間）を返す。
func TestPathSaysWhatItSearched(t *testing.T) {
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	if _, _, ok := findCtagsBin(); !ok {
		t.Skip("ctags is not installed")
	}
	e, _ := scenarioTree(t, filepath.Join("testdata", "scenarios", "path_stops"))
	ctx := context.Background()
	r, err := e.Path(ctx, "no_such_fn", "target", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Found || r.Visited != 0 || !strings.Contains(r.Hint, "no symbol named 'no_such_fn'") || !strings.Contains(r.Hint, "nothing was searched") || strings.Contains(r.Hint, "every function") {
		t.Errorf("undefined start: found=%v visited=%d hint=%q", r.Found, r.Visited, r.Hint)
	}
	r, err = e.Path(ctx, "start", "target", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Found || r.Visited == 0 || r.Elapsed == "" || !r.PointerSearch || r.DepthDown == 0 {
		t.Errorf("start -> target: found=%v visited=%d elapsed=%q pointers=%v down=%d", r.Found, r.Visited, r.Elapsed, r.PointerSearch, r.DepthDown)
	}
	// 外の関数に渡した関数は辿ったと言い、外の関数への呼び出しは辿っていないと言う
	if !strings.Contains(r.Hint, "passed to functions outside the tree") || !strings.Contains(r.Hint, "not defined in the tree were not followed") {
		t.Errorf("start -> target hint: %q", r.Hint)
	}
}
