package search

import "testing"

func TestDeclaratorNameAttributes(t *testing.T) {
	cases := map[string]string{
		// 前に置いた属性の後ろの、__ で始まる関数名
		"static void __acquires(&l)\n__libeth_tx_lock(struct q *q)": "__libeth_tx_lock",
		"void __printf(1, 2) __foo(const char *fmt, ...)":           "__foo",
		// 後ろの属性
		"static void f(void) __releases(&m)": "f",
		"int __foo(int a) __must_hold(&l)":   "__foo",
		// 後ろに属性が 2 つ並ぶ
		"static void f(struct rq *rq) __releases(rq->lock) __acquires(rq->lock)": "f",
		"int g(void) __attribute__((a)) __attribute__((b))":                      "g",
		"void h(int a) __must_hold(&l) __releases(&l)":                           "h",
		"static int print(const char *f, ...) __attribute__((format(x)))":        "print",
	}
	for in, want := range cases {
		if got := declaratorName(in); got != want {
			t.Errorf("declaratorName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMacroMisreadStructTag(t *testing.T) {
	if real, ok := MacroMisread("STACK_OF", "STACK_OF(struct foo) *list_foos(void)", nil); !ok || real != "list_foos" {
		t.Errorf("STACK_OF(struct foo) *list_foos: got %q %v", real, ok)
	}
}

func TestGlobIgnoresCase(t *testing.T) {
	globs := splitGlobs(SourceGlob)
	for _, n := range []string{"MAIN.C", "a.H", "x.Cpp"} {
		if !matchesAnyGlob(n, globs) {
			t.Errorf("%s should match the source glob", n)
		}
	}
}
