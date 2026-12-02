package render

import (
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// 上限で切った呼び出し元の一覧は、見出しの数が全部の数ではないと見出しで言う（--group でも）
func TestCallersHeaderSaysCapped(t *testing.T) {
	r := engine.CallersResult{Word: "kfree", Engine: "gtags", Depth: 1, Truncated: true, Cap: 1000,
		Callers: []engine.CallerNode{{Func: "f", File: "a/x.c", Line: 1, CallLine: 2}}}
	for _, by := range []string{"", "dir"} {
		head, _, _ := strings.Cut(CallersBy(r, by), "\n")
		if !strings.Contains(head, "capped: the first 1000 calling functions by path, a sample") {
			t.Errorf("group %q: header %q does not say it is a capped sample", by, head)
		}
	}
	r.Truncated, r.Cap = false, 0
	if head, _, _ := strings.Cut(CallersBy(r, ""), "\n"); strings.Contains(head, "capped") {
		t.Errorf("header %q says capped for a full list", head)
	}
}
