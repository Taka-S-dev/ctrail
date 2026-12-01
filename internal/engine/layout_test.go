package engine

import (
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// testEnv は索引の代わりに表で型を引く。
func testEnv(abi string, typedefs map[string]string, bodies map[string]string) *layoutEnv {
	a, _ := parseABI(abi)
	return &layoutEnv{
		abi: a,
		typedef: func(n string) (string, bool) {
			t, ok := typedefs[n]
			return t, ok
		},
		body: func(tag string) (*search.StructBody, bool) {
			src, ok := bodies[tag]
			if !ok {
				return nil, false
			}
			b := search.ParseStructBodyAt(strings.Split(src, "\n"), 1)
			return b, b != nil
		},
		eval: func(e string) (int64, bool, bool) {
			switch e {
			case "":
				return 0, true, true
			case "N":
				return 64, false, true
			}
			n, ok := evalInt(e)
			return n, false, ok
		},
		busy:  map[string]bool{},
		cache: map[string]sized{},
	}
}

func layoutOf(t *testing.T, env *layoutEnv, src string) bodyLayout {
	t.Helper()
	b := search.ParseStructBodyAt(strings.Split(src, "\n"), 1)
	if b == nil {
		t.Fatalf("no body: %s", src)
	}
	return env.layoutBody(b, nil)
}

// 大きさの分かっている単純な struct（gcc / MSVC の答え）と比べる。
func TestLayoutKnownSizes(t *testing.T) {
	cases := []struct {
		abi, src string
		size     int64
	}{
		{"lp64", "struct a { char c; int i; };", 8},
		{"lp64", "struct a { char c; double d; char e; };", 24},
		{"ilp32", "struct a { char c; double d; char e; };", 16},
		{"llp64", "struct a { char c; double d; char e; };", 24},
		{"lp64", "struct a { char c; long l; };", 16},
		{"llp64", "struct a { char c; long l; };", 8},
		{"ilp32", "struct a { char c; long l; };", 8},
		{"ilp32", "struct a { char c; long long x; };", 12},
		{"lp64", "struct a { char c; void *p; };", 16},
		{"ilp32", "struct a { char c; void *p; };", 8},
		{"lp64", "struct a { char c; long double x; };", 32},
		{"ilp32", "struct a { char c; long double x; };", 16},
		{"llp64", "struct a { char c; long double x; };", 16},
		{"lp64", "struct a { char c; void (*fn)(int, int); };", 16},
		{"lp64", "struct a { int a:3; int b:5; char c; };", 4},
		{"llp64", "struct a { int a:3; int b:5; char c; };", 8},
		{"lp64", "struct a { char a:4; char b:6; };", 2},
		{"lp64", "struct a { unsigned a:30; unsigned b:4; };", 8},
		{"lp64", "struct a { char c; int :0; char d; };", 5},
		{"lp64", "struct a { char c; int i; } __attribute__((packed));", 5},
		{"lp64", "struct a { char c; int i __attribute__((aligned(16))); };", 32},
		{"lp64", "struct a { char c; int i; } __attribute__((aligned(16)));", 16},
		{"lp64", "union a { char c[5]; int i; };", 8},
		{"lp64", "struct a { char c; struct { short s; char d; } in; };", 6},
		{"lp64", "struct a { char c; union { int i; char b; }; char e; };", 12},
		{"lp64", "struct a { int n; char d[]; };", 4},
		{"lp64", "struct a { char name[N]; int x; };", 68},
		{"lp64", "struct a { short s[3][2]; char c; };", 14},
		{"lp64", "struct a { char c; enum color e; };", 8},
		{"lp64", "struct a { char c; struct inner in; };", 16},
		{"lp64", "struct a { char c; Oid o; Relation r; };", 16},
		{"lp64", "struct a { char c; NameData n; };", 65},
		{"lp64", "struct a { size_t n; uint16_t u; };", 16},
		{"lp64", "struct a { char c; } __attribute__((aligned(sizeof(long))));", 8},
		{"ilp32", "struct a { char c; } __attribute__((aligned(sizeof(long))));", 4},
		{"lp64", "struct a { char c; _Atomic int n; };", 8},
		{"lp64", "struct a { int x; struct ip i; char c; };", 12},
		// typedef を索引が取りこぼしても、同じ名前の struct があればそれ
		{"lp64", "struct a { char c; ItemPtr p; };", 8},
		{"ilp32", "struct a { size_t n; uint16_t u; };", 8},
	}
	typedefs := map[string]string{
		"Oid":      "unsigned int",
		"Relation": "struct RelationData *",
		"NameData": "char[64]",
	}
	bodies := map[string]string{
		"inner":   "struct inner { long x; };",
		"ip":      "struct ip { unsigned short a, b; unsigned short p; } __attribute__((packed)) __attribute__((aligned(2)));",
		"ItemPtr": "typedef struct ItemPtr { unsigned short a, b; unsigned short p; } pg_attribute_packed() pg_attribute_aligned(2) ItemPtr;",
	}
	for _, c := range cases {
		bl := layoutOf(t, testEnv(c.abi, typedefs, bodies), c.src)
		if bl.stopped != "" {
			t.Errorf("%s %s: stopped: %s", c.abi, c.src, bl.stopped)
			continue
		}
		if bl.size != c.size {
			t.Errorf("%s %s: size %d, want %d", c.abi, c.src, bl.size, c.size)
		}
	}
}

func TestLayoutOffsets(t *testing.T) {
	bl := layoutOf(t, testEnv("lp64", nil, nil), "struct a { char c; short s; int a:3, b:7; double d; };")
	want := []int64{0, 16, 32, 35, 64} // ビット位置
	for i, w := range want {
		if got := bl.slots[i].bitOff; got != w {
			t.Errorf("member %d: bit offset %d, want %d", i, got, w)
		}
	}
}

// 大きさの分からないメンバーがあれば大きさは出さず、理由を言う。その先は止めずに、
// そのメンバーの終わりからの相対の位置で並べる。
func TestLayoutStopsAtUnknown(t *testing.T) {
	bl := layoutOf(t, testEnv("lp64", nil, nil), "struct a { int x; mystery_t m; char c; int y; };")
	if bl.stopped == "" || !strings.Contains(bl.stopped, "mystery_t") || !strings.HasPrefix(bl.stopped, "m:") {
		t.Errorf("stopped = %q", bl.stopped)
	}
	if bl.slots[0].known != true || bl.slots[0].rel != "" || bl.slots[1].known {
		t.Errorf("slots: %+v", bl.slots)
	}
	if s := bl.slots[2]; !s.known || s.rel != "m" || s.bitOff != 0 {
		t.Errorf("member after the unknown one: %+v", s)
	}
	if s := bl.slots[3]; !s.known || s.rel != "m" || s.bitOff != 32 {
		t.Errorf("second member after the unknown one: %+v", s)
	}
	bl = layoutOf(t, testEnv("lp64", nil, nil), "struct a { int x; DECLARE_BITMAP(b, 8); };")
	if !strings.Contains(bl.stopped, "macro") {
		t.Errorf("stopped = %q", bl.stopped)
	}
	bl = layoutOf(t, testEnv("lp64", nil, nil), "struct a { int x; char buf[UNKNOWN_LEN]; };")
	if !strings.Contains(bl.stopped, "UNKNOWN_LEN") {
		t.Errorf("stopped = %q", bl.stopped)
	}
}

// 自分を含む struct（ポインタでなく）で止まる。無限に辿らない。
func TestLayoutSelfReference(t *testing.T) {
	env := testEnv("lp64", nil, map[string]string{"loop": "struct loop { int x; struct loop l; };"})
	if s := env.namedBody("loop"); s.why == "" {
		t.Errorf("want unknown, got %+v", s)
	}
	env = testEnv("lp64", nil, map[string]string{"list": "struct list { struct list *next; int v; };"})
	if s := env.namedBody("list"); s.why != "" || s.size != 16 {
		t.Errorf("got %+v", s)
	}
}
