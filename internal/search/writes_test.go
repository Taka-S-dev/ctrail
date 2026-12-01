package search

import (
	"strings"
	"testing"
)

// 組み込みの表だけ（木を読まない）で、呼び出しを通した書き込みを判定する。
func TestCallWriteBuiltins(t *testing.T) {
	cases := []struct {
		text      string
		sure, may bool
	}{
		{"WRITE_ONCE(pgdat->x, order);", true, false},
		{"WRITE_ONCE(x, 0);", true, false},
		{"use(READ_ONCE(p->x));", false, false},
		{"atomic_set(&s->x, 1);", true, false},
		{"atomic_add(n, &s->x);", true, false},
		{"atomic_read(&s->x);", false, false},
		{"set_bit(FLAG, &s->x);", true, false},
		{"memcpy(&s->x, src, n);", true, false},
		{"memcpy(dst, &s->x, n);", false, false},
		{"memcpy(s->x, src, n);", false, true}, // x が配列なら書き込み
		{"smp_store_release(&s->x, v);", true, false},
		{"rcu_assign_pointer(s->x, p);", true, false},
		{"foo(&(s->x), 1);", false, true},
		{"foo(s->x, 1);", false, false},
		{"s->ops->set(&s->x);", false, true},
		{"if (s->x == 1)", false, false},
		{"y = s->x;", false, false},
		{"n = offsetof(struct t, x);", false, true},
	}
	re := assignMatcher("x")
	for _, c := range cases {
		sure, may := (*Writers)(nil).lineWrites(c.text, "x", re)
		if sure != c.sure || may != c.may {
			t.Errorf("%q: sure=%v may=%v, want %v %v", c.text, sure, may, c.sure, c.may)
		}
	}
}

func TestCallWriteValue(t *testing.T) {
	text := "WRITE_ONCE(s->state, ST_RUN);"
	cws := (*Writers)(nil).CallWritesIn(text, "state")
	if len(cws) != 1 || !cws[0].Sure || cws[0].Value != 1 {
		t.Fatalf("got %+v", cws)
	}
	if got := callArgs(text, cws[0].Open); len(got) != 2 || got[1] != "ST_RUN" {
		t.Errorf("args %q", got)
	}
}

func TestAccessesThroughCalls(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"WRITE_ONCE(s->x, 1);", "write"},
		{"atomic_inc(&s->x);", "read,write"},
		{"memset(&x, 0, sizeof(x));", "read,write"}, // sizeof(x) は読み出し
		{"f(&s->x);", "addr"},
	} {
		if got := AccessLabel(Accesses(c.text, "x", nil)); got != c.want {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
		}
	}
}

// マクロの本体の読み方: 引数そのもの・指す先への書き込み、読むだけ、本体の分からない関数へ渡す。
func TestAnalyzeMacroParam(t *testing.T) {
	var w *Writers
	cases := []struct {
		body, param string
		want        paramWrite
	}{
		{"((x) = (v))", "x", paramWrite{lvalue: true, value: 1}},
		{"((p)->blk = (b), (p)->off = (o))", "p", paramWrite{pointee: true, value: -1}},
		{"(*(p) = 0)", "p", paramWrite{pointee: true, value: -1}},
		{"((p)->blk)", "p", paramWrite{value: -1}},
		{"WRITE_ONCE(x, v)", "x", paramWrite{lvalue: true, value: 1}},
		{"memset(p, 0, sizeof(*p))", "p", paramWrite{pointee: true, value: -1}},
		{"helper(p)", "p", paramWrite{passed: true, value: -1}},
		{"do { (x)++; } while (0)", "x", paramWrite{lvalue: true, rmw: true, value: -1}},
		{"BlockIdSet(&(p)->blk, 1)", "p", paramWrite{passed: true, value: -1}},
		{"keep = (p)", "p", paramWrite{passed: true, value: -1}},
	}
	for _, c := range cases {
		got := w.analyzeParam("M", c.body, c.param, []string{"x", "v", "p", "b", "o"}, 0)
		if got != c.want {
			t.Errorf("%q %s: got %+v, want %+v", c.body, c.param, got, c.want)
		}
	}
}

func TestConstPointee(t *testing.T) {
	for decl, want := range map[string]bool{
		"const ItemPointerData *p": true,
		"ItemPointerData *p":       false,
		"T *const p":               false,
		"const T **pp":             false,
		"const struct tid *a":      true,
	} {
		if got := constPointee(decl); got != want {
			t.Errorf("%q: got %v", decl, got)
		}
	}
	if n := paramName("const struct tid *a"); n != "a" {
		t.Errorf("paramName %q", n)
	}
}

// 状態の遷移は WRITE_ONCE を通しても起きる。
func TestStatesThroughWriteOnce(t *testing.T) {
	src := `struct m { int st; };
void f(struct m *m)
{
	if (m->st == ST_A)
		WRITE_ONCE(m->st, ST_B);
}`
	trs := scanStateLines(strings.Split(src, "\n"), "st")
	if len(trs) != 1 || trs[0].To != "ST_B" || trs[0].Via != "WRITE_ONCE" {
		t.Fatalf("got %+v", trs)
	}
}
