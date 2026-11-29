package search

import (
	"strings"
	"testing"
)

func TestParseStructBodyAt(t *testing.T) {
	src := `typedef struct LWLock
{
	uint16		tranche;		/* tranche ID */
	pg_atomic_uint32 state;		/* state of exclusive/nonexclusive lockers */
#ifdef LOCK_DEBUG
	pg_atomic_uint32 nwaiters;
	struct PGPROC *owner;
#endif
	unsigned int a:3, b:5;
	unsigned :2;
	char name[NAMEDATALEN], *p, **pp;
	void (*cb)(int x, int y);
	union {
		int i;
		struct { short lo, hi; } half;
	};
	struct inner { int v; } in, *inp;
	DECLARE_BITMAP(bits, 8);
	int tail __attribute__((aligned(16)));
	char flex[FLEXIBLE_ARRAY_MEMBER];
	enum { HRR_NONE = 0, HRR_PENDING } hrr;
	enum { LOCAL_ONLY };
	struct_group(headers,
		__u8 pkt_type:3;
		__u16 proto;
	);
} __attribute__((packed)) LWLock;
`
	b := ParseStructBodyAt(strings.Split(src, "\n"), 1)
	if b == nil {
		t.Fatal("no body")
	}
	if !b.Packed || b.Kind != "struct" {
		t.Errorf("packed=%v kind=%s", b.Packed, b.Kind)
	}
	var got []string
	for _, m := range b.Members {
		s := m.Name + "|" + m.Type
		if m.Ptr > 0 {
			s += "|*" + strings.Repeat("*", m.Ptr-1)
		}
		if m.Bits != "" {
			s += "|:" + m.Bits
		}
		if len(m.Array) > 0 {
			s += "|[" + strings.Join(m.Array, "][") + "]"
		}
		if m.FuncPtr {
			s += "|fp"
		}
		if m.Macro {
			s += "|macro"
		}
		if m.Nested != nil {
			s += "|nested" + itoa(len(m.Nested.Members))
		}
		if m.Aligned != "" {
			s += "|al" + m.Aligned
		}
		s += "@" + itoa(m.Line)
		got = append(got, s)
	}
	want := []string{
		"tranche|uint16@3",
		"state|pg_atomic_uint32@4",
		"nwaiters|pg_atomic_uint32@6",
		"owner|struct PGPROC|*@7",
		"a|unsigned int|:3@9",
		"b|unsigned int|:5@9",
		"|unsigned|:2@10",
		"name|char|[NAMEDATALEN]@11",
		"p|char|*@11",
		"pp|char|**@11",
		"cb|void|fp@12",
		"|union|nested2@13",
		"in|struct|nested1@17",
		"inp|struct|*|nested1@17",
		"|DECLARE_BITMAP(bits, 8)|macro@18",
		"tail|int|al16@19",
		"flex|char|[FLEXIBLE_ARRAY_MEMBER]@20",
		"hrr|enum@21",
		"headers|struct|nested2@23",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if u := b.Members[11].Nested; u != nil {
		if u.Kind != "union" || u.Members[1].Name != "half" || len(u.Members[1].Nested.Members) != 2 {
			t.Errorf("nested union read wrong: %+v", u)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// #pragma pack は読まないが、見えたことは伝える（定義の前でも本体の中でも）。
func TestParseStructBodyPragmaPack(t *testing.T) {
	before := "#pragma pack(push, 1)\nstruct a {\n\tchar c;\n\tint i;\n};\n"
	if b := ParseStructBodyAt(strings.Split(before, "\n"), 2); b == nil || !b.Pragma || len(b.Members) != 2 {
		t.Errorf("before: %+v", b)
	}
	inside := "struct a {\n\tchar c;\n#pragma pack(1)\n\tint i;\n};\n"
	if b := ParseStructBodyAt(strings.Split(inside, "\n"), 1); b == nil || !b.Pragma || len(b.Members) != 2 {
		t.Errorf("inside: %+v", b)
	}
	none := "struct a {\n\tchar c;\n};\n"
	if b := ParseStructBodyAt(strings.Split(none, "\n"), 1); b == nil || b.Pragma {
		t.Errorf("none: %+v", b)
	}
}
