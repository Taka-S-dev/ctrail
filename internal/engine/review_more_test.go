package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

func requireIndexers(t *testing.T) {
	t.Helper()
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	if _, _, ok := findCtagsBin(); !ok {
		t.Skip("ctags is not installed")
	}
}

// 長い関数の本体を縮めても、呼び出しの行（後ろのものも）と return は残す
func TestContextKeepsLateCalls(t *testing.T) {
	requireIndexers(t)
	e, _ := scenarioTree(t, filepath.Join("testdata", "scenarios", "context_long"))
	r, err := e.Context(context.Background(), "big", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var shown strings.Builder
	for _, c := range r.Body {
		if !c.Elided {
			shown.WriteString(c.Text + "\n")
		}
	}
	for _, want := range []string{"callee00();", "callee18();", "callee19();", "return a;"} {
		if !strings.Contains(shown.String(), want) {
			t.Errorf("context of big elided %q", want)
		}
	}
}

func TestStripAttrsNested(t *testing.T) {
	cases := map[string]string{
		"static struct ops x __attribute__((aligned(8))) =": "static struct ops x =",
		"static struct ops x __read_mostly =":               "static struct ops x =",
		`const struct ops y __section(".data") =`:           "const struct ops y =",
	}
	for in, want := range cases {
		if got := stripAttrs(in); got != want {
			t.Errorf("stripAttrs(%q) = %q, want %q", in, got, want)
		}
	}
}

// マクロの本体の数と文字の中の英字は、足りないマクロの名前にしない
func TestMacroLiteralsAreNotNames(t *testing.T) {
	for _, body := range []string{"(1UL << 3)", "(~0U)", "0x00000001", "1e3", "0b101", "('a')", `"name"`} {
		if w := reFlag.FindAllString(reMacroLiteral.ReplaceAllString(body, " "), -1); len(w) != 0 {
			t.Errorf("%s: names %v", body, w)
		}
	}
	if w := reFlag.FindAllString(reMacroLiteral.ReplaceAllString("(1UL << UNKNOWN_SHIFT)", " "), -1); len(w) != 1 || w[0] != "UNKNOWN_SHIFT" {
		t.Errorf("got %v", w)
	}
}

// ctags が tags を書けなかったら、索引づくりは失敗と言う（古い tags を新しいとして使わない）
func TestIndexReportsCtagsFailure(t *testing.T) {
	if _, _, ok := findCtagsBin(); !ok {
		t.Skip("ctags is not installed")
	}
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.c"), []byte("int f(void) { return 0; }\n"), 0o644)
	os.Mkdir(filepath.Join(root, "tags"), 0o755) // tags がフォルダなので書けない
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	r := e.Index(context.Background(), IndexOptions{Ctags: true}, nil)
	for _, s := range r.Steps {
		if s.Index == "ctags" && s.OK {
			t.Errorf("ctags step reported OK: %+v", s)
		}
	}
}

func TestSmartCaseIgnoresRegexEscapes(t *testing.T) {
	if hasUpper(`foo\S+bar`, true) || hasUpper(`\Wx\D`, true) {
		t.Error("a regex escape turned on case-sensitive search")
	}
	if !hasUpper(`\SFoo`, true) || !hasUpper(`\S`, false) {
		t.Error("a real upper-case letter must still count")
	}
}

// ツリーを歩くとき（cycles、hubs、unused）、リンクを辿らない。リンクがツリーの外の
// ファイルを指していても開かない
func TestTreeWalkSkipsLinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.c"), []byte("int a(void) { return 0; }\n"), 0o644)
	os.WriteFile(filepath.Join(outside, "x.c"), []byte("int x(void) { return 1; }\n"), 0o644)
	if err := os.Symlink(filepath.Join(outside, "x.c"), filepath.Join(root, "link.c")); err != nil {
		t.Skip("cannot create file links here: ", err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	_, files, _, err := e.scopeFiles("")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(filepath.ToSlash(f), "/link.c") {
			t.Errorf("the walk kept a link out of the tree: %s", f)
		}
	}
}
