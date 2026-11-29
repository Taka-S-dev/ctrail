package render

import (
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// 呼び元を引けなかった context は「呼び元なし」と言わず、引けなかったことと理由を出す
func TestContextShowsFailedSection(t *testing.T) {
	r := engine.ContextResult{Func: "f", Def: engine.Def{File: "a.c", Line: 1}, Sections: []engine.ContextSection{
		{Name: "callees", State: engine.SectionPartial, Reason: "cut at 20 of 31"},
		{Name: "callers", State: engine.SectionFailed, Reason: "rg: broken pipe"},
	}}
	s := Context(r)
	if strings.Contains(s, "none found") {
		t.Errorf("a failed caller lookup reads as no callers:\n%s", s)
	}
	for _, want := range []string{"callers: failed (rg: broken pipe)", "callees: partial (cut at 20 of 31)"} {
		if !strings.Contains(s, want) {
			t.Errorf("want %q in:\n%s", want, s)
		}
	}
}
