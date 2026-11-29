package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// macroRoot は #define の小さな木を作り、索引を作る（expand は索引の #define を使う）。
func macroRoot(t *testing.T) string {
	t.Helper()
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	dir := t.TempDir()
	src := "#define BASE 4\n#define LIMIT (BASE * 2)\n#define LIMIT2 (LIMIT + 1)\nint f(void) { return LIMIT2; }\n"
	if err := os.WriteFile(filepath.Join(dir, "a.h"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runMain(t, "--root", dir, "index"); code != 0 {
		t.Fatalf("index: code=%d stderr=%q", code, errOut)
	}
	return dir
}

func runMain(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Main(args, &out, &errOut)
	return out.String(), errOut.String(), code
}

// macro --expand X は、使い方の表のとおり expand X と同じ答えを出す（フラグも同じに効く）
func TestMacroExpandFlagIsExpand(t *testing.T) {
	dir := macroRoot(t)
	cases := []struct{ macro, expand []string }{
		{[]string{"macro", "--expand", "LIMIT2"}, []string{"expand", "LIMIT2"}},
		{[]string{"macro", "-expand", "LIMIT2 + 1"}, []string{"expand", "LIMIT2 + 1"}},
		{[]string{"macro", "--expand=LIMIT2"}, []string{"expand", "LIMIT2"}},
		{[]string{"macro", "LIMIT2", "--expand", "--steps"}, []string{"expand", "LIMIT2", "--steps"}},
		{[]string{"macro", "--expand", "LIMIT2", "--use", "LIMIT=a.h"}, []string{"expand", "LIMIT2", "--use", "LIMIT=a.h"}},
	}
	for _, tc := range cases {
		mOut, mErr, mCode := runMain(t, append([]string{"--root", dir}, tc.macro...)...)
		eOut, eErr, eCode := runMain(t, append([]string{"--root", dir}, tc.expand...)...)
		if eCode != 0 || !strings.Contains(eOut, "(4 * 2)") {
			t.Fatalf("%v: code=%d stderr=%q, want the macros expanded, got:\n%s", tc.expand, eCode, eErr, eOut)
		}
		if mCode != 0 || mOut != eOut {
			t.Errorf("%v: code=%d stderr=%q\ngot:\n%s\nwant (same as %v):\n%s", tc.macro, mCode, mErr, mOut, tc.expand, eOut)
		}
	}
}

// --expand のない macro NAME は今までどおり値を出す
func TestMacroWithoutExpandStillEvaluates(t *testing.T) {
	dir := macroRoot(t)
	out, errOut, code := runMain(t, "--root", dir, "macro", "LIMIT2")
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "9") {
		t.Errorf("want the value 9, got:\n%s", out)
	}
}

func TestTakeExpandFlag(t *testing.T) {
	cases := []struct {
		in   []string
		want string
		ok   bool
	}{
		{[]string{"--expand", "X"}, "X", true},
		{[]string{"X", "-expand"}, "X", true},
		{[]string{"--expand=X", "--steps"}, "X,--steps", true},
		{[]string{"X", "Y"}, "X,Y", false},
		{[]string{"--", "--expand"}, "--,--expand", false},
		{[]string{"--expander"}, "--expander", false},
	}
	for _, tc := range cases {
		got, ok := takeExpandFlag(tc.in)
		if strings.Join(got, ",") != tc.want || ok != tc.ok {
			t.Errorf("takeExpandFlag(%v) = %v, %v; want %s, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
