package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 本体は関数の範囲で返す。関数の中のどの行から引いても関数全体になり、コメントの中の
// ブレースで途中で切れず、次の関数を引けば次の関数になる。最寄りの { を探していた頃は
// ラベルの後ろの行からそのブロックだけを返し、ext4_rename が途中で終わり、
// ext4_rename2 を引くと ext4_rename が返った。
func TestExtractFuncBodyUsesFunctionRange(t *testing.T) {
	src := strings.Join([]string{
		"/* f does things */", // 1
		"static int",          // 2
		"f(int a,",            // 3
		"  int b)",            // 4
		"{",                   // 5
		"\tif (a) {",          // 6
		"\t\t/* that's because { is here */",
		"\t\tgoto out;", // 8
		"\t}",           // 9
		"out:",          // 10
		"\tif (b) {",    // 11
		"\t\treturn 1;", // 12
		"\t}",           // 13
		"\treturn 0;",   // 14
		"}",             // 15
		"",              // 16
		"static int g(void)",
		"{",           // 18
		"\treturn 2;", // 19
		"}",           // 20
	}, "\n") + "\n"
	file := filepath.Join(t.TempDir(), "a.c")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ line, start, end int }{
		{3, 1, 15},
		{8, 1, 15},
		{12, 1, 15},
		{17, 17, 20},
	} {
		_, s, e, err := ExtractFuncBody(file, c.line)
		if err != nil {
			t.Fatal(err)
		}
		if s != c.start || e != c.end {
			t.Errorf("line %d: got %d-%d, want %d-%d", c.line, s, e, c.start, c.end)
		}
	}
}
