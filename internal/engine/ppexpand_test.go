package engine

import (
	"strings"
	"testing"
)

// ppRun は #define の並びで text を展開し、結果と手順の数を返す。
func ppRun(t *testing.T, defs []string, text string) (string, []string, []string) {
	t.Helper()
	ms := map[string]*ppMacro{}
	for _, d := range defs {
		m, ok := parseDefine(d)
		if !ok {
			t.Fatalf("not a #define: %q", d)
		}
		ms[m.Name] = &m
	}
	var steps, notes []string
	x := &ppExpander{
		lookup: func(n string) (*ppMacro, bool) { m, ok := ms[n]; return m, ok },
		onStep: func(name string, _ []string, out, in []ppTok) {
			steps = append(steps, name+": "+renderPP(append(cloneToks(out), in...)))
		},
		onNote: func(s string) { notes = append(notes, s) },
	}
	return renderPP(x.expand(lexPP(text), true)), steps, notes
}

func TestPPExpand(t *testing.T) {
	cases := []struct {
		name string
		defs []string
		in   string
		want string
	}{
		{"object", []string{"#define A 1 + B", "#define B 2"}, "x = A;", "x = 1 + 2;"},
		{"function", []string{"#define MAX(a, b) ((a) > (b) ? (a) : (b))"}, "MAX(x, y+1)", "((x) > (y+1) ? (x) : (y+1))"},
		{"nested parens in args", []string{"#define F(a, b) a | b"}, "F(g(1, 2), (3, 4))", "g(1, 2) | (3, 4)"},
		{"braces do not protect commas", []string{"#define F(a, b) [a][b]"}, "F({1, 2})", "[{1][2}]"},
		{"stringize", []string{"#define S(x) #x"}, `S(a  +   "b\n" 'c')`, `"a + \"b\\n\" 'c'"`},
		{"stringize keeps macro names", []string{"#define S(x) #x", "#define A 1"}, "S(A)", `"A"`},
		{"xstr", []string{"#define S(x) #x", "#define XS(x) S(x)", "#define A 1"}, "XS(A)", `"1"`},
		{"paste", []string{"#define CAT(a, b) a ## b"}, "CAT(foo, _bar)(1)", "foo_bar(1)"},
		{"paste is not pre-expanded", []string{"#define CAT(a, b) a ## b", "#define X 1"}, "CAT(X, Y)", "XY"},
		{"paste then rescan", []string{"#define CAT(a, b) a ## b", "#define XY 7"}, "CAT(X, Y)", "7"},
		{"paste empty", []string{"#define CAT(a, b) a ## b"}, "CAT(, y) CAT(x, ) CAT(,)", "y x"},
		{"paste chain", []string{"#define C3(a, b, c) a ## b ## c"}, "C3(x, 1, _y)", "x1_y"},
		{"paste punct", []string{"#define ARROW(a, b) a - ## > b"}, "ARROW(p, q)", "p -> q"},
		{"recursion stops", []string{"#define foo foo + 1"}, "foo", "foo + 1"},
		{"mutual recursion stops", []string{"#define f(a) a*g", "#define g(a) f(a)"}, "f(2)(9)", "2*9*g"},
		{"self in argument", []string{"#define f(x) (x + 1)"}, "f(f(1))", "((1 + 1) + 1)"},
		{"object refers to itself through another", []string{"#define A B", "#define B A"}, "A B", "A B"},
		{"function name without call", []string{"#define f(x) x"}, "p = f;", "p = f;"},
		{"call across rescan", []string{"#define f(x) [x]", "#define g f"}, "g(1)", "[1]"},
		{"variadic", []string{"#define LOG(fmt, ...) printf(fmt, __VA_ARGS__)"}, `LOG("%d %d", a, b)`, `printf("%d %d", a, b)`},
		{"variadic missing", []string{"#define V(a, ...) f(a)"}, "V(1)", "f(1)"},
		{"gnu comma paste empty", []string{"#define E(fmt, ...) p(fmt, ## __VA_ARGS__)"}, `E("x") E("y", 1)`, `p("x") p("y", 1)`},
		{"gnu named variadic", []string{"#define E(fmt, args...) p(fmt, args)"}, "E(1, 2, 3)", "p(1, 2, 3)"},
		{"va opt", []string{"#define F(a, ...) f(a __VA_OPT__(,) __VA_ARGS__)"}, "F(1) F(1, 2)", "f(1) f(1 , 2)"},
		{"standard example", []string{"#define x 3", "#define f(a) f(x * (a))", "#define z z[0]"}, "f(y+1) + f(f(z))", "f(3 * (y+1)) + f(3 * (f(3 * (z[0]))))"},
		{"do not merge tokens", []string{"#define NEG -1"}, "-NEG", "- -1"},
		{"empty function macro", []string{"#define NOTHING()"}, "a NOTHING() b", "a b"},
		{"comment in body", []string{"#define A 1 /* one */ + 2"}, "A", "1 + 2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, notes := ppRun(t, c.defs, c.in)
			if got != c.want {
				t.Errorf("got  %s\nwant %s (notes %v)", got, c.want, notes)
			}
		})
	}
}

func TestPPExpandSteps(t *testing.T) {
	defs := []string{
		"#define SSL_CTRL_MODE 33",
		"#define SSL_MODE_AUTO_RETRY 0x00000004U",
		"#define SSL_CTX_set_mode(ctx,op) SSL_CTX_ctrl((ctx),SSL_CTRL_MODE,(op),NULL)",
	}
	got, steps, _ := ppRun(t, defs, "SSL_CTX_set_mode(ctx, SSL_MODE_AUTO_RETRY)")
	if want := "SSL_CTX_ctrl((ctx),33,(0x00000004U),NULL)"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	want := []string{
		"SSL_CTX_set_mode: SSL_CTX_ctrl((ctx),SSL_CTRL_MODE,(0x00000004U),NULL)",
		"SSL_CTRL_MODE: SSL_CTX_ctrl((ctx),33,(0x00000004U),NULL)",
	}
	if strings.Join(steps, "\n") != strings.Join(want, "\n") {
		t.Errorf("steps\n%s\nwant\n%s", strings.Join(steps, "\n"), strings.Join(want, "\n"))
	}
}

func TestPPExpandArgCount(t *testing.T) {
	got, _, notes := ppRun(t, []string{"#define F(a, b) a+b"}, "F(1)")
	if got != "F(1)" || len(notes) != 1 || !strings.Contains(notes[0], "takes 2 arguments, got 1") {
		t.Errorf("got %s, notes %v", got, notes)
	}
	// 引数を取らないマクロに引数を渡したら展開しない
	got, _, notes = ppRun(t, []string{"#define F() 0"}, "F(1)")
	if got != "F(1)" || len(notes) != 1 {
		t.Errorf("got %s, notes %v", got, notes)
	}
}

func TestPPExpandLimit(t *testing.T) {
	// 1 段ごとに倍になる定義は、字句の数の上限で止まる
	defs := []string{"#define D(x) x x"}
	in := strings.Repeat("D(", 20) + "a" + strings.Repeat(")", 20)
	ms := map[string]*ppMacro{}
	m, _ := parseDefine(defs[0])
	ms[m.Name] = &m
	x := &ppExpander{lookup: func(n string) (*ppMacro, bool) { m, ok := ms[n]; return m, ok }}
	x.expand(lexPP(in), true)
	if x.stopped == "" {
		t.Error("expected the expansion to stop at a limit")
	}
}

func TestParseDefine(t *testing.T) {
	m, ok := parseDefine("# define F (x) x")
	if !ok || m.Func || renderPP(m.Body) != "(x) x" {
		t.Errorf("space before ( makes an object-like macro: %+v", m)
	}
	m, ok = parseDefine("#define G(a, ...) a")
	if !ok || !m.Func || !m.Variadic || strings.Join(m.Params, ",") != "a,__VA_ARGS__" {
		t.Errorf("variadic: %+v", m)
	}
	if _, ok := parseDefine("#undef F"); ok {
		t.Error("#undef is not a #define")
	}
}
