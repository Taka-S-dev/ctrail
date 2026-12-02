package render

import (
	"fmt"
	"strings"
	"testing"
)

func TestFitKeepsHintsAndSaysWhatWasCut(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString("  row of output that is about forty chars\n")
	}
	b.WriteString("hint: narrow it\nwarning: the index is stale\n")
	got := Fit(b.String(), 2000)
	if len(got) > 2000 {
		t.Fatalf("want at most 2000 chars, got %d", len(got))
	}
	if !strings.Contains(got, "output cut at 2000 characters") || !strings.HasSuffix(got, "hint: narrow it\nwarning: the index is stale\n") {
		t.Errorf("want the cut noted and the hint and warning kept, got the tail %q", got[len(got)-200:])
	}
	if Fit("short\n", 2000) != "short\n" || Fit(b.String(), 0) != b.String() {
		t.Error("want short text and a zero limit left alone")
	}
}

// 小さな予算でも、見出しと最初の行（切ってでも）を残す。全部を出す別の形（--json）は勧めない
func TestFitTinyBudgetKeepsTheFirstRow(t *testing.T) {
	text := "callers of LockBuffer (gtags, depth 1)\n" + strings.Repeat("  brininsert  src/backend/access/brin/brin.c:349  call 424: LockBuffer(buf, BUFFER_LOCK_UNLOCK);  [when in loop; if autosummarize && heapBlk > 0]\n", 50)
	got := Fit(text, 400)
	if n := len([]rune(got)); n > 400 {
		t.Fatalf("got %d characters, want <= 400", n)
	}
	if !strings.Contains(got, "callers of LockBuffer") || !strings.Contains(got, "  brininsert  src/backend") {
		t.Errorf("want the header and the start of the first row:\n%s", got)
	}
	if strings.Contains(got, "--json") {
		t.Errorf("a cut answer must not advise --json (larger, with no cap):\n%s", got)
	}
}

// 切った行がどこにあったかを、ディレクトリごとの数で言う（次の問いで --dir に渡せる）
func TestFitSaysWhereTheCutRowsAre(t *testing.T) {
	var b strings.Builder
	b.WriteString("refs of X (gtags): 120\n")
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, "  src/backend/storage/f%d.c:%d [fn]  X = 1;\n", i%12, i+1)
	}
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "  src/include/utils/h%d.h:%d  extern int X;\n", i%3, i+1)
	}
	got := FitAdvice(b.String(), 2400, "narrow with --dir")
	if !strings.Contains(got, "in src/backend/storage/ (12 files)") || !strings.Contains(got, "in src/include/utils/ (3 files)") {
		t.Errorf("want the cut rows counted per directory:\n%s", got)
	}
	if !strings.Contains(got, "narrow with --dir") {
		t.Errorf("want the advice given:\n%s", got)
	}
	if n := len([]rune(got)); n > 2400 {
		t.Errorf("got %d characters, want <= 2400", n)
	}
}
