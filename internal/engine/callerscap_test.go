package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// 直接の呼び出し元が上限を超えたら、一覧はパスの順の先頭からの抜き出しだと言う。索引はあるので
// 「テキストの走査に落ちた」とは言わない。所ごとに数える（All）ときは全部を読む
func TestCallersCapIsSample(t *testing.T) {
	files := map[string]string{"lib/target.c": "void target(void) { }\n"}
	for _, d := range []string{"a", "z"} {
		var b strings.Builder
		b.WriteString("void target(void);\n")
		for i := 0; i < 6; i++ {
			fmt.Fprintf(&b, "void %s_caller%d(void)\n{\n\ttarget();\n}\n", d, i)
		}
		files[d+"/calls.c"] = b.String()
	}
	e := visTree(t, IndexOptions{Gtags: true, Ctags: true}, files)
	defer func(c, a int) { callerSitesCap, callerSitesAllCap = c, a }(callerSitesCap, callerSitesAllCap)
	callerSitesCap, callerSitesAllCap = 5, 100

	ctx := context.Background()
	r, err := e.CallersWith(ctx, CallersOptions{Word: "target", Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Truncated || r.Cap != 5 {
		t.Fatalf("truncated=%v cap=%d, want a capped list of 5", r.Truncated, r.Cap)
	}
	if strings.Contains(r.Hint, "text-scan") || !strings.Contains(r.Hint, "first 5 by path") {
		t.Errorf("hint = %q, want it to say the list is the first 5 by path", r.Hint)
	}
	all, err := e.CallersWith(ctx, CallersOptions{Word: "target", Depth: 1, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if all.Truncated || len(all.Callers) != 12 {
		t.Errorf("All: truncated=%v callers=%d, want all 12", all.Truncated, len(all.Callers))
	}
}
