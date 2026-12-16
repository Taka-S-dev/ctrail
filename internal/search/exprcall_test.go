package search

import (
	"strings"
	"testing"
)

func TestExprCallsIn(t *testing.T) {
	for _, tt := range []struct{ line, want string }{
		{"return tbl[i](x);", "tbl|[]"},
		{"r = tbl[idx[i]](x);", "tbl|[]"},
		{"tbl[a][b](x);", "tbl|[]"},
		{"c->tbl[i](x);", "c.tbl[]"},
		{"a->b[i].tbl[j](x);", "a->b[i].tbl[]"},
		{"get()->tbl[i](x);", ".tbl[]"},
		{"(*tbl[i])(x);", "tbl|[]"},
		{"return (*p->m)(x);", "p.m"},
		{"(void)(*t[i].m)(x);", "t[i].m"},
		{"if (ok) (*t[i].m)(x);", "t[i].m"},
		// 呼び出しではない
		{"int (*tbl[4])(int);", ""},
		{"static void *(*tbl[4])(int);", ""},
		{"x = tbl[i] + (y);", ""},
		{"p = new int[3](x);", "int|[]"},
		{"f(tbl[i]);", ""},
		{"(*fp)(x);", ""},
		{"return [x](int);", ""},
	} {
		var got []string
		for _, c := range exprCallsIn(tt.line) {
			s := c.name + "|"
			if c.member {
				s = c.receiver + "." + c.name
			}
			if c.subscript {
				s += "[]"
			}
			got = append(got, s)
		}
		if g := strings.Join(got, " "); g != tt.want {
			t.Errorf("%q: got %q, want %q", tt.line, g, tt.want)
		}
	}
}
