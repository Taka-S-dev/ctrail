package search

import (
	"strconv"
	"strings"
	"testing"
)

func TestEnumAt(t *testing.T) {
	src := `#define BASE 0x10
typedef enum state_e
{
	ST_A,			/* first state,
					 * spans two lines */
	ST_B = BASE,	// from a macro
	ST_C,
	/* before D */
	ST_D = ST_B + 4,
	ST_NEG = -2,
	ST_NEXT,
#ifdef HAVE_X
	ST_X,
#endif
	ST_AFTER,
	ST_SET = 1 << 3,
#if 0
	ST_DEAD,
#endif
	ST_LIVE,
#ifdef A
	ST_E1 = 40,
#else
	ST_E2 = 40,
#endif
	ST_F,
	ST_CH = 'A'
} state_t;
`
	lines := strings.Split(src, "\n")
	resolve := func(name string) (string, bool) {
		if name == "BASE" {
			return "0x10", true
		}
		return "", false
	}
	want := map[string]string{
		"ST_A": "0", "ST_B": "16", "ST_C": "17", "ST_D": "20", "ST_NEG": "-2", "ST_NEXT": "-1",
		"ST_X": "0", "ST_AFTER": "?", "ST_SET": "8", "ST_DEAD": "9", "ST_LIVE": "9",
		"ST_E1": "40", "ST_E2": "40", "ST_F": "41", "ST_CH": "65",
	}
	// 頭・閉じ・メンバーのどの行から引いても同じ enum になる
	for _, at := range []int{2, 3, 7, 28} {
		b, ok := EnumAt(lines, at)
		if !ok {
			t.Fatalf("line %d: not found", at)
		}
		if b.Tag != "state_e" || b.Typedef != "state_t" || b.Head != 2 || b.Open != 3 || b.Close != 28 {
			t.Fatalf("line %d: %+v", at, b)
		}
		b.Eval(resolve, nil)
		if len(b.Members) != len(want) {
			t.Fatalf("members %d, want %d: %+v", len(b.Members), len(want), b.Members)
		}
		for _, m := range b.Members {
			got := "?"
			if m.Known {
				got = strconv.FormatInt(m.Value, 10)
			}
			if got != want[m.Name] {
				t.Errorf("%s = %s, want %s (%s)", m.Name, got, want[m.Name], m.Why)
			}
		}
	}
	b, _ := EnumAt(lines, 5)
	b.Eval(resolve, nil)
	byName := map[string]EnumMember{}
	for _, m := range b.Members {
		byName[m.Name] = m
	}
	if c := byName["ST_A"].Comment; c != "first state, spans two lines" {
		t.Errorf("ST_A comment %q", c)
	}
	if c := byName["ST_B"].Comment; c != "from a macro" {
		t.Errorf("ST_B comment %q", c)
	}
	if c := byName["ST_D"].Comment; c != "before D" {
		t.Errorf("ST_D comment %q", c)
	}
	if c := byName["ST_X"].Cond; len(c) != 1 || c[0] != "#ifdef HAVE_X" {
		t.Errorf("ST_X cond %v", c)
	}
	if c := byName["ST_E2"].Cond; len(c) != 1 || c[0] != "#else of #ifdef A" {
		t.Errorf("ST_E2 cond %v", c)
	}
	if byName["ST_AFTER"].Why == "" || byName["ST_F"].Line != 26 {
		t.Errorf("ST_AFTER why %q, ST_F line %d", byName["ST_AFTER"].Why, byName["ST_F"].Line)
	}
}

func TestEnumAtOneLineAndNotEnum(t *testing.T) {
	lines := []string{"typedef enum { P, Q = 5, R } pq_t;", "struct s {", "\tint a;", "};"}
	b, ok := EnumAt(lines, 1)
	if !ok || b.Typedef != "pq_t" || b.Tag != "" || len(b.Members) != 3 {
		t.Fatalf("%v %+v", ok, b)
	}
	b.Eval(nil, nil)
	if b.Members[2].Value != 6 || !b.Members[2].Known {
		t.Errorf("R = %d", b.Members[2].Value)
	}
	if _, ok := EnumAt(lines, 3); ok {
		t.Errorf("a struct member was read as an enum")
	}
}
