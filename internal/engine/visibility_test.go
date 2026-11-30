package engine

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

func TestStaticDeclAcrossAttributeLines(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		line  int
		want  bool
	}{
		{"attributes and return type on their own lines",
			[]string{"static", "__attribute__((noinline))", "__attribute__((used))", "__attribute__((cold))", "int", "helper(void)", "{ return 0; }"}, 6, true},
		{"comment between static and the name",
			[]string{"static int", "/* the helper", " * used only here */", "helper(void)", "{"}, 4, true},
		{"line comment between static and the name",
			[]string{"static int // keep it local", "helper(void)", "{"}, 2, true},
		{"one line",
			[]string{"static inline int helper(void) { return 0; }"}, 1, true},
		{"static of the previous declaration does not leak",
			[]string{"static int counter;", "int", "helper(void)", "{"}, 3, false},
		{"static in a comment above is not the declaration",
			[]string{"}", "/* unlike the static helper elsewhere */", "int helper(void)", "{"}, 3, false},
		{"static inside an attribute argument",
			[]string{"__attribute__((section(\"static\")))", "int helper(void)", "{"}, 2, false},
		{"directive is a boundary",
			[]string{"#define X static", "int helper(void)", "{"}, 2, false},
		{"external",
			[]string{"int", "helper(void)", "{"}, 2, false},
	}
	for _, c := range cases {
		if got := isStaticIn(c.lines, c.line); got != c.want {
			t.Errorf("%s: isStaticIn = %v, want %v", c.name, got, c.want)
		}
	}
}

// ヘッダーの static は、呼ぶ側のファイルが（間接にも）取り込んでいると見えたときだけ確かな行き先
func TestHeaderStaticNeedsInclude(t *testing.T) {
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	e, _ := scenarioTree(t, filepath.Join("testdata", "scenarios", "header_static_include"))
	l := &linkage{defs: []funcDef{{File: "lib/unrelated.h", Line: 2, Static: true}}}
	ctx := context.Background()
	cases := []struct {
		site     string
		wantSure bool
	}{
		{"app/main.c", false},
		{"app/other.c", true},
		{"app/deep.c", true},
		{"lib/unrelated.h", true},
	}
	for _, c := range cases {
		got, sure := e.reachesSure(ctx, l, c.site)
		if got != "lib/unrelated.h" || sure != c.wantSure {
			t.Errorf("reachesSure from %s = %q sure=%v, want lib/unrelated.h sure=%v", c.site, got, sure, c.wantSure)
		}
	}
	// 取り込みの見えないヘッダーの static より、外部リンケージの定義を選ぶ（確かとはしない）
	l = &linkage{defs: []funcDef{{File: "lib/unrelated.h", Line: 2, Static: true}, {File: "lib/ext.c", Line: 1}}}
	if got, sure := e.reachesSure(ctx, l, "app/main.c"); got != "lib/ext.c" || sure {
		t.Errorf("reachesSure from app/main.c = %q sure=%v, want lib/ext.c sure=false", got, sure)
	}
	if got, sure := e.reachesSure(ctx, l, "app/other.c"); got != "lib/unrelated.h" || !sure {
		t.Errorf("reachesSure from app/other.c = %q sure=%v, want lib/unrelated.h sure=true", got, sure)
	}
}
