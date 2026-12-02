package cli

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

func TestSplitLoc(t *testing.T) {
	cases := []struct {
		in         string
		file       string
		start, end int
	}{
		{"net/rx.c:15", "net/rx.c", 15, 0},
		{"net/rx.c:15-20", "net/rx.c", 15, 20},
		{"net/rx.c", "net/rx.c", 0, 0},
		{`C:\src\rx.c:7`, `C:\src\rx.c`, 7, 0},
		{"C:/src/rx.c", "C:/src/rx.c", 0, 0},
	}
	for _, c := range cases {
		f, s, e := splitLoc(c.in)
		if f != c.file || s != c.start || e != c.end {
			t.Errorf("splitLoc(%q) = %q %d %d", c.in, f, s, e)
		}
	}
}

func TestFlagsAfterArguments(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	depth := fs.Int("depth", 1, "")
	c := &call{fs: fs, pos: []string{"rx_parse", "--depth", "3", "extra"}}
	if err := c.parse(); err != nil {
		t.Fatal(err)
	}
	if *depth != 3 || strings.Join(c.pos, ",") != "rx_parse,extra" {
		t.Errorf("depth=%d pos=%v", *depth, c.pos)
	}
}

func TestUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"nope"}, &out, &errOut); code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "unknown command") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestMissingArgument(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"callers"}, &out, &errOut); code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "usage: ctrail callers") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestArrowAndDoubleDashAreArguments(t *testing.T) {
	cases := []struct {
		in, pos, filter string
	}{
		{"->next --limit 3", "->next", ""},
		{"--limit 3 ->next", "->next", ""},
		{"--filter ->x word", "word", "->x"},
		{"-- -a -b", "-a,-b", ""},
		{"word -- --limit", "word,--limit", ""},
	}
	for _, c := range cases {
		fs := flag.NewFlagSet("x", flag.ContinueOnError)
		fs.Int("limit", 0, "")
		filter := fs.String("filter", "", "")
		cl := &call{fs: fs, pos: strings.Fields(c.in)}
		if err := cl.parse(); err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if got := strings.Join(cl.pos, ","); got != c.pos || *filter != c.filter {
			t.Errorf("%q: pos=%q filter=%q", c.in, got, *filter)
		}
	}
}

func TestBadFlagIsAUsageError(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"read", "a.c", "--bogus"}, &out, &errOut); code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if n := strings.Count(errOut.String(), "flag provided but not defined"); n != 1 {
		t.Errorf("the error was printed %d times:\n%s", n, errOut.String())
	}
}

// --max-chars はコマンド名より前に置いてもよい（--root / --json と同じ）
func TestMaxCharsBeforeCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"--max-chars", "x", "status"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "--max-chars takes a number") {
		t.Errorf("bad number: code=%d stderr=%q", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := Main([]string{"--max-chars", "300", "--root", t.TempDir(), "read", "nope.c"}, &out, &errOut); code == 2 {
		t.Errorf("--max-chars before the command was rejected: %q", errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := Main([]string{"--max-chars=100", "help"}, &out, &errOut); code != 0 {
		t.Errorf("--max-chars=N before the command: code=%d stderr=%q", code, errOut.String())
	}
}

// 差分と名前の両方を渡したら、名前を黙って捨てずに使い方の誤り
func TestImpactDiffWithName(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"impact", "--diff", "x.patch", "foo"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "not both") {
		t.Errorf("code=%d stderr=%q", code, errOut.String())
	}
}

// body FILE:A-B の B を黙って捨てない。行の範囲は read へ案内する
func TestBodyRangeIsUsageError(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main([]string{"body", "a.c:10-20"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "read a.c:A-B") {
		t.Errorf("code=%d stderr=%q", code, errOut.String())
	}
}

// 索引が古いことの注意も --max-chars の内に数える
func TestFitWithWarningCountsTheWarning(t *testing.T) {
	text := strings.Repeat("row of the answer\n", 40)
	w := "warning: the gtags index is older than some sources"
	got := fitWithWarning(text, w, 300, "")
	if n := len([]rune(got)); n > 300 {
		t.Errorf("got %d characters, want <= 300:\n%s", n, got)
	}
	if !strings.Contains(got, w) {
		t.Errorf("the warning was cut:\n%s", got)
	}
	if got := fitWithWarning("short\n", w, 0, ""); got != "short\n"+w+"\n" {
		t.Errorf("no limit: %q", got)
	}
}
