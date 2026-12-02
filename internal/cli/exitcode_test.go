package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 終了コードの決まり: 答えた（知らない名前も含む）は 0、使い方の誤り（フラグが取らない値）は
// 仕事の前に 2
func TestExitCodes(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".ctrail"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.c"), []byte("int palloc(int n)\n{\n\treturn n;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		args []string
		rc   int
		out  string
	}{
		{[]string{"body", "nosuchfn"}, 0, "nosuchfn: no definition"},
		{[]string{"raises", "nosuchfn"}, 0, "nosuchfn: no definition"},
		{[]string{"sym", "palloc", "--kind", "function"}, 2, "did you mean func?"},
		{[]string{"callers", "palloc", "--format", "svg"}, 2, `not "svg"`},
		{[]string{"search", "x", "--group", "bogus"}, 2, "--group takes"},
		{[]string{"callers", ""}, 2, "usage: ctrail callers"},
		{[]string{"value", "abc"}, 2, "not an integer"},
		{[]string{"sym", "("}, 2, "invalid pattern"},
		{[]string{"callers", "palloc", "--value", "3"}, 2, "--value needs --arg"},
		{[]string{"callers", "palloc", "--arg", "0"}, 2, "counts arguments from 1"},
		{[]string{"callers", "palloc", "--depth", "0"}, 2, "--depth must be 1"},
		{[]string{"refs", "palloc", "--limit", "-1"}, 2, "--limit must be 0"},
		{[]string{"refs", "palloc", "--format", "svg"}, 2, `not "svg"`},
		{[]string{"body", "a.c:99"}, 2, "a.c has 4 lines"},
		{[]string{"ifdef", "a.c:99"}, 2, "a.c has 4 lines"},
		{[]string{"callees", "a.c:0"}, 2, "line numbers start at 1"},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		rc := Main(append([]string{"--root", root}, c.args...), &out, &errb)
		if rc != c.rc || !strings.Contains(out.String()+errb.String(), c.out) {
			t.Errorf("%v: rc=%d (want %d)\nout %q\nerr %q", c.args, rc, c.rc, out.String(), errb.String())
		}
	}
}
