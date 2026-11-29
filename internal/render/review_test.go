package render

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

func TestFitSmallBudget(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 50; i++ {
		b.WriteString("line of text\n")
	}
	b.WriteString("hint: narrow it\n")
	for _, max := range []int{50, 100, 250, 400} {
		if got := Fit(b.String(), max); len(got) > max {
			t.Errorf("Fit(_, %d) returned %d characters", max, len(got))
		}
	}
}

func TestCallersCountsRowsPastTheCap(t *testing.T) {
	var top []engine.CallerNode
	for i := 0; i < 300; i++ {
		n := engine.CallerNode{Func: "f", File: "a.c", Line: 1, CallLine: 2}
		n.Callers = []engine.CallerNode{{Func: "g", File: "a.c", Line: 3}, {Func: "h", File: "a.c", Line: 4}}
		top = append(top, n)
	}
	out := Callers(engine.CallersResult{Word: "x", Depth: 2, Callers: top})
	want := fmt.Sprintf("... %d more rows", 900-maxRows*3)
	if !strings.Contains(out, want) {
		t.Errorf("want %q, got the tail %q", want, out[len(out)-120:])
	}
}

// 直接の呼び出しだけの長い経路を、深くして見つけたときは「関数ポインタを通した」と言わない
func TestPathLongerThanDepthIsNotThroughPointers(t *testing.T) {
	out := Path(engine.PathResult{From: "f1", To: "f6", Found: true, Hops: 5, Path: []engine.Step{{Func: "f1"}, {Func: "f6"}}})
	if strings.Contains(out, "function pointers") {
		t.Errorf("got %q", out)
	}
}

func TestRefsSaysWhatWasLeftOut(t *testing.T) {
	out := References(engine.RefResult{Word: "x", Refs: []engine.Ref{{File: "a.c", Line: 1, Text: "p->x = 1;"}}, Unsure: 3})
	if !strings.Contains(out, "3 use(s) of .x") {
		t.Errorf("got %q", out)
	}
}

func TestPathShowsItsHint(t *testing.T) {
	out := Path(engine.PathResult{From: "a", To: "b", Found: true, Hops: 1, Hint: "this chain is longer than --depth 1",
		Path: []engine.Step{{Func: "a", File: "x.c", CallLine: 3}, {Func: "b"}}})
	if !strings.Contains(out, "longer than --depth") {
		t.Errorf("got %q", out)
	}
}

// 予算は文字で数える（日本語の行でバイトで数えると、ずっと手前で切れる）
func TestFitCountsCharacters(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 30; i++ {
		b.WriteString("  // 状態を初期化する\n") // 12 文字 + 改行、36 バイト + 改行
	}
	text := b.String()
	if got := Fit(text, 500); got != text {
		t.Errorf("a 420-character answer was cut at 500: %d characters left", len([]rune(got)))
	}
}
