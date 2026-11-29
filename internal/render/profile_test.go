package render

import (
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// ビルドの設定で評価した答えを行に添える。切れている行は、どこでも定義されない
// フラグの見込みではなく、設定の値を決め手として言う。
func TestCondWithProfile(t *testing.T) {
	tests := []struct {
		c    engine.Cond
		want string
	}{
		{engine.Cond{If: []string{"CONFIG_DEBUG"}, Built: "no", By: []string{"CONFIG_DEBUG undefined"}},
			"  [#if CONFIG_DEBUG] (compiled out by the profile: CONFIG_DEBUG undefined)"},
		{engine.Cond{If: []string{"CONFIG_NET"}, Built: "yes", By: []string{"CONFIG_NET=1"}},
			"  [#if CONFIG_NET] (built by the profile: CONFIG_NET=1)"},
		{engine.Cond{If: []string{"X"}, Built: "unknown", By: []string{"X not given"}, Unset: []string{"X"}},
			"  [#if X] (profile does not decide: X not given) (X defined nowhere in the tree)"},
	}
	for _, tt := range tests {
		if got := cond(&tt.c); got != tt.want {
			t.Errorf("cond(%+v)\n got  %q\n want %q", tt.c, got, tt.want)
		}
	}
	r := engine.IfdefResult{File: "a.c", Line: 5, Guarded: true,
		Frames:  nil,
		Profile: &engine.IfdefAnswer{State: "unknown", By: []string{"USE_X not given"}}}
	if out := Ifdef(r); !strings.Contains(out, "profile: unknown (not given: USE_X not given)") || !strings.Contains(out, "--define") {
		t.Errorf("Ifdef with an unknown answer:\n%s", out)
	}
}
