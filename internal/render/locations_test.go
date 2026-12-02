package render

import (
	"strings"
	"testing"
)

// 飛び先の一覧: 場所のある行は FILE:LINE:COL: text、行番号だけの行は見出しのファイル、
// 呼び出し元の行は呼び出しの行、場所の無い行は # の注釈
func TestLocationsJumpList(t *testing.T) {
	text := strings.Join([]string{
		"callers of f (gtags, depth 1): 2 call(s)",
		"  g  src/a.c:10  call 14: f(x);",
		"    +1 more call(s) in this function:",
		"      call 20: f(y);",
		"exits of h (src/b.c:5-40): 1 exit(s)",
		"     12 return -1;  [when if !p]",
		"hint: narrow it",
	}, "\n")
	got := Locations(text, func(file string, line int) int { return 3 })
	want := strings.Join([]string{
		"# callers of f (gtags, depth 1): 2 call(s)",
		"src/a.c:14:3: g call 14: f(x);",
		"# +1 more call(s) in this function:",
		"src/a.c:20:3: call 20: f(y);",
		"src/b.c:5:3: exits of h (lines 5-40): 1 exit(s)",
		"src/b.c:12:3: return -1; [when if !p]",
		"# hint: narrow it",
	}, "\n") + "\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// 場所を抜いた見出しに、空の () や "; "、"at"、行の頭の ":" を残さない
func TestLocationsTidyHeaders(t *testing.T) {
	cases := map[string]string{
		"impact of mdreadv (func; src/md.c:859): 3 function(s)":                         "src/md.c:859:1: impact of mdreadv (func): 3 function(s)",
		"error sites reachable from heap_insert (src/heapam.c:2151), 2 callee level(s)": "src/heapam.c:2151:1: error sites reachable from heap_insert, 2 callee level(s)",
		"locks in heap_insert  src/heapam.c:2151-2334":                                  "src/heapam.c:2151:1: locks in heap_insert lines 2151-2334",
		"exits of heap_delete (src/heapam.c:2853-3266): 4 exit(s), 1 label(s)":          "src/heapam.c:2853:1: exits of heap_delete (lines 2853-3266): 4 exit(s), 1 label(s)",
		"exported by EXPORT_SYMBOL at net/core/dev.c:1933 (not a call; not listed)":     "net/core/dev.c:1933:1: exported by EXPORT_SYMBOL (not a call; not listed)",
		"      net/ipv4/tcp_ipv4.c:2319: ret = tcp_v4_do_rcv(sk, skb);":                 "net/ipv4/tcp_ipv4.c:2319:1: ret = tcp_v4_do_rcv(sk, skb);",
	}
	for in, want := range cases {
		if got := strings.TrimRight(Locations(in, nil), "\n"); got != want {
			t.Errorf("Locations(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}
