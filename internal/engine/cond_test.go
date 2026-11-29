package engine

import "testing"

func TestLikely(t *testing.T) {
	unset := map[string]bool{"CONFIG_X": true, "NO_Y": true}
	for _, c := range []struct {
		conds []string
		want  string
	}{
		{[]string{"CONFIG_X"}, "off"},
		{[]string{"!NO_Y"}, "on"},
		{[]string{"defined(CONFIG_X)"}, "off"},
		{[]string{"!defined(NO_Y)"}, "on"},
		{[]string{"!NO_Y", "CONFIG_X"}, "off"},
		{[]string{"HAVE_Z"}, ""},             // 定義されているフラグは分からない
		{[]string{"CONFIG_X || HAVE_Z"}, ""}, // 単純でない式は決めない
		{[]string{"!NO_Y", "HAVE_Z"}, ""},    // 決め手が足りない
		{[]string{"CONFIG_X > 2"}, ""},
	} {
		if got := likely(c.conds, unset); got != c.want {
			t.Errorf("likely(%q) = %q, want %q", c.conds, got, c.want)
		}
	}
}
