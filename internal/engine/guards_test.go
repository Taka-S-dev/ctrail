package engine

import (
	"strings"
	"testing"
)

// guardsOf は src の中で「x();」がある行の条件を返す。src の1行目が関数の始まり。
func guardsOf(src string) string {
	lines := strings.Split(src, "\n")
	target := 0
	for i, l := range lines {
		if strings.Contains(l, "x();") {
			target = i + 1
		}
	}
	return strings.Join(guardsIn(lines, 1, target), " | ")
}

func TestGuardsIn(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"block if", "void f(void)\n{\n\tif (a) {\n\t\tx();\n\t}\n}", "if a"},
		{"braceless if", "void f(void)\n{\n\tif (a)\n\t\tx();\n}", "if a"},
		{"else", "void f(void)\n{\n\tif (a) {\n\t\ty();\n\t} else {\n\t\tx();\n\t}\n}", "else of a"},
		{"braceless else", "void f(void)\n{\n\tif (a)\n\t\ty();\n\telse\n\t\tx();\n}", "else of a"},
		{"else if", "void f(void)\n{\n\tif (a) {\n\t\ty();\n\t} else if (b) {\n\t\tx();\n\t}\n}", "else of a | if b"},
		{"braceless else if", "void f(void)\n{\n\tif (a)\n\t\ty();\n\telse if (b)\n\t\tx();\n}", "else of a | if b"},
		{"else after else if", "void f(void)\n{\n\tif (a)\n\t\ty();\n\telse if (b) {\n\t\tz();\n\t} else\n\t\tx();\n}", "else of a | else of b"},
		{"else if with a block", "void f(void)\n{\n\tif (a)\n\t\ty();\n\telse if (b)\n\t{\n\t\tif (c)\n\t\t\tx();\n\t}\n}", "else of a | if b | if c"},
		{"case", "void f(int s)\n{\n\tswitch (s) {\n\tcase ST_IDLE:\n\t\tx();\n\t\tbreak;\n\t}\n}", "case ST_IDLE"},
		{"second case", "void f(int s)\n{\n\tswitch (s) {\n\tcase A:\n\t\ty();\n\t\tbreak;\n\tdefault:\n\t\tx();\n\t}\n}", "default"},
		{"early return", "int f(char *p)\n{\n\tif (!p)\n\t\treturn -1;\n\tx();\n\treturn 0;\n}", "p"},
		{"early return one line", "int f(char *p)\n{\n\tif (!p) return -1;\n\tx();\n}", "p"},
		{"early return on a compound test", "int f(int a, int b)\n{\n\tif (a && b)\n\t\treturn 0;\n\tx();\n}", "!(a && b)"},
		{"early return on a negated call", "int f(T *t)\n{\n\tif (!IsValid(t))\n\t\treturn 0;\n\tx();\n}", "IsValid(t)"},
		{"early return on a negated compound", "int f(int a, int b)\n{\n\tif (!(a || b))\n\t\treturn 0;\n\tx();\n}", "a || b"},
		{"early return on a pointer member", "int f(S *s)\n{\n\tif (!s->ok)\n\t\treturn 0;\n\tx();\n}", "s->ok"},
		{"nested", "void f(void)\n{\n\tfor (i = 0; i < n; i++) {\n\t\tif (b) {\n\t\t\tx();\n\t\t}\n\t}\n}", "in loop | if b"},
		{"after a closed if", "void f(void)\n{\n\tif (a) {\n\t\ty();\n\t}\n\tx();\n}", ""},
		{"do while", "void f(void)\n{\n\tdo {\n\t\tx();\n\t} while (c);\n}", "in do-while"},
		{"early return inside block only", "void f(void)\n{\n\tif (a) {\n\t\tif (e) return;\n\t\ty();\n\t}\n\tx();\n}", ""},
		{"elog ERROR is an early exit", "void f(void)\n{\n\tif (MyProc == NULL)\n\t\telog(PANIC, \"\");\n\tif (w != 0)\n\t\telog(ERROR, \"\");\n\tx();\n}", "!(MyProc == NULL) | !(w != 0)"},
		{"multi-line ereport ERROR is an early exit", "void f(void)\n{\n\tif (a || b)\n\t\tereport(ERROR,\n\t\t\t(errcode(E),\n\t\t\t errmsg(\"\")));\n\tx();\n}", "!(a || b)"},
		{"elog LOG is not an exit", "void f(void)\n{\n\tif (a)\n\t\telog(LOG, \"\");\n\tx();\n}", ""},
		{"BUG abort panic exit unreachable", "void f(void)\n{\n\tif (a) BUG();\n\tif (b) abort();\n\tif (c) panic(\"\");\n\tif (d) exit(1);\n\tif (e) __builtin_unreachable();\n\tx();\n}", "!(a) | !(b) | !(c) | !(d) | !(e)"},
		{"loop macro with a brace", "void f(void)\n{\n\tlist_for_each_entry(pos, head, member) {\n\t\tx();\n\t}\n}", "in loop"},
		{"loop macro with a brace on the next line", "void f(void)\n{\n\tproclist_foreach_modify(iter, &w, link)\n\t{\n\t\tif (b)\n\t\t\tx();\n\t}\n}", "in loop | if b"},
		{"loop macro with one statement", "void f(void)\n{\n\tforeach(lc, list)\n\t\tx();\n}", "in loop"},
		{"loop macro body is over", "void f(void)\n{\n\tforeach(lc, list)\n\t\ty();\n\tx();\n}", ""},
		{"a call named foreach ending in ; is not a loop", "void f(void)\n{\n\tforeach_reset(lc);\n\tx();\n}", ""},
		{"label resets early exits", "int f(void)\n{\n\tif (a)\n\t\tgoto out;\n\ty();\nout:\n\tx();\n}", ""},
		{"condition after a label", "int f(void)\n{\n\tif (a)\n\t\tgoto out;\nout:\n\ty();\n\tif (err)\n\t\tx();\n}", "if err"},
		{"early exit after a label", "int f(void)\n{\nout:\n\ty();\n\tif (err)\n\t\tgoto again;\n\tx();\n}", "!(err)"},
		{"repeated early exits on the same test", "int f(void)\n{\n\tif (retval)\n\t\tgoto out;\n\tretval = g();\n\tif (retval)\n\t\tgoto out;\n\tif (retval)\n\t\tgoto out;\n\tx();\n}", "!(retval)"},
		{"condition with call", "void f(void)\n{\n\tif (check(a, b) && c) {\n\t\tx();\n\t}\n}", "if check(a, b) && c"},
	}
	for _, c := range cases {
		if got := guardsOf(c.src); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
