package render

import (
	"testing"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

func TestIndexProgressLine(t *testing.T) {
	got := IndexProgress([]engine.IndexProgress{
		{Index: "gtags", Phase: "building", Done: 1204, Total: 5310, Approx: true, Elapsed: 41 * time.Second},
		{Index: "ctags", Phase: "building", Elapsed: 40 * time.Second},
	})
	if want := "gtags building 1,204/~5,310 files (22%) · ctags building · 0:41"; got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	// 見積もりの間は 100% と言わない
	got = IndexProgress([]engine.IndexProgress{{Index: "gtags", Phase: "building", Done: 100, Total: 100, Approx: true}})
	if want := "gtags building 100/~100 files (99%) · 0:00"; got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// 人が端末で見る 1 行は、全体の数が分かる索引を棒グラフにする（終わった索引は文字だけ）。
func TestIndexProgressBar(t *testing.T) {
	got := IndexProgressBar([]engine.IndexProgress{
		{Index: "gtags", Phase: "building", Done: 1204, Total: 3900, Approx: true, Elapsed: 41 * time.Second},
		{Index: "ctags", Phase: "building", Elapsed: 40 * time.Second},
	})
	if want := "gtags [██████░░░░░░░░░░░░░░] 30% 1,204/~3,900 files · ctags building · 0:41"; got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}
