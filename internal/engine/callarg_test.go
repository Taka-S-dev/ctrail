package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// 文字列の中の // や /* はコメントではない。先にコメントを消すと後ろの引数が消える
func TestCallArgCommentMarkersInStrings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.c")
	src := "void f(void) {\n" +
		"\tfetch(\"http://example.com\", handler, 3);\n" +
		"\tput(\"a/*b\", x, y); /* c */\n" +
		"\tput2(/* first */ a, // why\n" +
		"\t     b);\n" +
		"\tput3('\"', z);\n" +
		"}\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		line int
		name string
		n    int
		want string
	}{
		{2, "fetch", 1, `"http://example.com"`},
		{2, "fetch", 2, "handler"},
		{2, "fetch", 3, "3"},
		{3, "put", 1, `"a/*b"`},
		{3, "put", 3, "y"},
		{4, "put2", 1, "a"},
		{4, "put2", 2, "b"},
		{6, "put3", 2, "z"},
	}
	for _, c := range cases {
		if got := callArg(p, c.line, c.name, c.n); got != c.want {
			t.Errorf("callArg(%s:%d, %d) = %q, want %q", c.name, c.line, c.n, got, c.want)
		}
	}
}
