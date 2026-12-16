package engine

import (
	"strings"
	"testing"
)

func TestSubstMacroArgs(t *testing.T) {
	for _, tt := range []struct {
		body         string
		params, vals []string
		want         string
	}{
		{"{ k, f }", []string{"k", "f"}, []string{"1", "g"}, "{ 1, g }"},
		{"{ #f, f, my_f }", []string{"f"}, []string{"g"}, `{ "g", g, my_f }`},
		{"a ## b", []string{"a", "b"}, []string{"x", "y"}, "x ## y"},
		{"do_##f", []string{"f"}, []string{"g"}, "do_##g"},
		// 入れた値の中の引数の名前は、もう一度は置き換えない
		{"a b", []string{"a", "b"}, []string{"b b", "a a"}, "b b a a"},
	} {
		if got, ok := substMacroArgs(tt.body, tt.params, tt.vals); !ok || got != tt.want {
			t.Errorf("%q: got %q (%v), want %q", tt.body, got, ok, tt.want)
		}
	}
	if _, ok := substMacroArgs(strings.Repeat("a ", 2000), []string{"a"}, []string{strings.Repeat("x", 2000)}); ok {
		t.Error("an expansion over the limit must be refused")
	}
}
