package search

import "testing"

// 読み出しの判定は書き込みの判定の裏返し。++ と複合代入は読みと書きの両方、
// & はアドレス（読む行に数える）。
func TestAccessLabel(t *testing.T) {
	cases := []struct {
		text, want string
	}{
		{"x = 1;", "write"},
		{"y = x;", "read"},
		{"if (x == 1)", "read"},
		{"x++;", "read,write"},
		{"--x;", "read,write"},
		{"x += 1;", "read,write"},
		{"x = x + 1;", "read,write"},
		{"f(&x);", "addr"},
		{"p = & x;", "addr"},
		{"memcpy(&dst, &s->x, n);", "addr"},
		{"q = &(s->x);", "addr"},
		{"q = (char *)&x;", "addr"},
		{"return &x;", "addr"},
		{"m = n & x;", "read"},
		{"m = (n) & x;", "read"},
		{"if (a && x)", "read"},
		{"s->x = 0;", "write"},
		{"x[i] = 0;", "read"},
		{"x->f = 0;", "read"},
		{"t = s->x;", "read"},
		{"f(s->x, &x);", "read,addr"},
	}
	for _, c := range cases {
		if got := AccessLabel(Accesses(c.text, "x", nil)); got != c.want {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
		}
	}
}

func TestReadAtSkipsPlainWrites(t *testing.T) {
	if got := ReadAt("x = 1;", "x", nil); len(got) != 0 {
		t.Errorf("a plain assignment is not a read: %v", got)
	}
	// `len = skb->len` は左がローカルへの書き込み、右がメンバーの読み出し
	got := ReadAt("len = skb->len;", "len", nil)
	if len(got) != 1 || got[0] != 11 {
		t.Errorf("got %v, want [11]", got)
	}
}
