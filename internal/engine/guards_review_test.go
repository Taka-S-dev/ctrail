package engine

import (
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// guardsAtX は src の中の x(); の行を囲む実行時の条件を返す（関数は 1 行目から）。
func guardsAtX(src string) string {
	lines := strings.Split(src, "\n")
	code := search.CodeLines(lines)
	for i, l := range lines {
		if strings.Contains(l, "x();") {
			return strings.Join(guardsIn(code, 1, i+1), " | ")
		}
	}
	return "?"
}

func TestGuardsForms(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"after do-while", "void f(void)\n{\n\tdo {\n\t\ty();\n\t} while (c);\n\tx();\n}", ""},
		{"after empty while", "void f(void)\n{\n\twhile (busy())\n\t\t;\n\tx();\n}", ""},
		{"early exit stays in its case", "void f(int s)\n{\n\tswitch (s) {\n\tcase A:\n\t\tif (e)\n\t\t\treturn;\n\t\ty();\n\t\tbreak;\n\tcase B:\n\t\tx();\n\t}\n}", "case B"},
		{"goto label rejoins", "void f(void)\n{\n\tif (!p)\n\t\tgoto out;\n\ty();\nout:\n\tx();\n}", ""},
		{"continue under braceless for", "void f(void)\n{\n\tfor (i = 0; i < n; i++)\n\t\tif (a[i] == 0)\n\t\t\tcontinue;\n\tx();\n}", ""},
		{"return under braceless if", "void f(void)\n{\n\tif (a)\n\t\tif (b)\n\t\t\treturn;\n\tx();\n}", ""},
		{"char case label", "void f(int c)\n{\n\tswitch (c) {\n\tcase EOF:\n\t\tbreak;\n\tcase 'x':\n\t\tx();\n\t}\n}", "case (char)"},
		{"preprocessor line", "void f(void)\n{\n\ty();\n#ifdef X\n\tif (a) {\n\t\tx();\n\t}\n#endif\n}", "if a"},
		{"braceless else nests", "void f(void)\n{\n\tif (a)\n\t\tif (b)\n\t\t\ty();\n\t\telse\n\t\t\tx();\n}", "if a | else of b"},
		{"braceless body of for", "void f(void)\n{\n\tfor (;;)\n\t\tif (a)\n\t\t\tx();\n}", "in loop | if a"},
		{"early exit in else if", "void f(void)\n{\n\tif (a)\n\t\ty();\n\telse if (e)\n\t\treturn;\n\tx();\n}", ""},
		{"label named like default", "void f(void)\n{\n\tif (e)\n\t\tgoto defaults;\n\ty();\ndefaults:\n\tx();\n}", ""},
		{"early exit inside an if block", "void f(void)\n{\n\tif (q) {\n\t\tif (e)\n\t\t\treturn;\n\t\tx();\n\t}\n}", "if q | !(e)"},
		{"early exit inside a case", "void f(int s)\n{\n\tswitch (s) {\n\tcase A:\n\t\tif (e)\n\t\t\tbreak;\n\t\tx();\n\t}\n}", "case A | !(e)"},
		// 今まで通り
		{"plain early return", "void f(void)\n{\n\tif (!p)\n\t\treturn;\n\tx();\n}", "p"},
		{"nested if", "void f(void)\n{\n\tif (a) {\n\t\tif (b) {\n\t\t\tx();\n\t\t}\n\t}\n}", "if a | if b"},
	}
	for _, c := range cases {
		if got := guardsAtX(c.src); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestLeadingCommentSkipsTrailingComments(t *testing.T) {
	lines := []string{"#define A 1 /* first */", "#define B 2 /* second */"}
	if got := leadingComment(lines, 2); got != "" {
		t.Errorf("a trailing comment on the line above became the doc: %q", got)
	}
	lines = []string{"/* adds one */", "int g; /* counter */", "", "int foo(void)"}
	if got := leadingComment(lines, 4); got != "" {
		t.Errorf("got %q", got)
	}
	lines = []string{"/*", " * adds one", " */", "int foo(void)"}
	if got := leadingComment(lines, 4); got != "adds one" {
		t.Errorf("block comment: got %q", got)
	}
	if got := clipText("あいうえお", 8); got != "あ..." {
		t.Errorf("clipText cut inside a character: %q", got)
	}
}

func TestCondFlagsSkipsNumbers(t *testing.T) {
	got := condFlags([]string{"OPENSSL_VERSION_NUMBER >= 0x10100000L", "LIMIT > 10UL"})
	if len(got) != 2 || got[0] != "OPENSSL_VERSION_NUMBER" || got[1] != "LIMIT" {
		t.Errorf("got %v", got)
	}
}
