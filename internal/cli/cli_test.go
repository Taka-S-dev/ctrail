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
	if n := strings.Count(errOut.String(), "unknown flag --bogus"); n != 1 {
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

// 使い方: CMD -h と help CMD は stdout に、--flag の形で、例と共通のフラグを分けて出す。
// 打ち間違いには「もしかして」を 1 行だけ出し、使い方を全部は出さない
func TestHelpAndTypos(t *testing.T) {
	run := func(args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		rc := Main(args, &out, &errb)
		return out.String(), errb.String(), rc
	}
	for _, args := range [][]string{{"callers", "-h"}, {"help", "callers"}} {
		out, errs, rc := run(args...)
		if rc != 0 || errs != "" || !strings.Contains(out, "usage: ctrail callers NAME") || !strings.Contains(out, "example:\n  ctrail callers") ||
			!strings.Contains(out, "  --depth N ") || !strings.Contains(out, "global flags") || strings.Contains(out, "\n  -depth") {
			t.Errorf("%v: rc=%d stderr=%q\n%s", args, rc, errs, out)
		}
		// 共通のフラグの前に置いた値を既定として出さない
		if strings.Contains(out, `(default "`) {
			t.Errorf("%v echoes a value as a default:\n%s", args, out)
		}
	}
	if out, _, rc := run("--version"); rc != 0 || out != "ctrail "+Version+"\n" {
		t.Errorf("--version: rc=%d %q", rc, out)
	}
	if _, errs, rc := run("caller", "x"); rc != 2 || !strings.Contains(errs, "did you mean callers?") || len(errs) > 200 {
		t.Errorf("caller: rc=%d %q", rc, errs)
	}
	if _, errs, rc := run("callers", "x", "--dept", "2"); rc != 2 || !strings.Contains(errs, "did you mean --depth?") || len(errs) > 200 {
		t.Errorf("--dept: rc=%d %q", rc, errs)
	}
	// 一覧の行は 110 桁に収める
	out, _, _ := run("-h")
	for _, l := range strings.Split(out, "\n") {
		if len(l) > 110 {
			t.Errorf("long line in the command list: %q", l)
		}
	}
	// どのコマンドにも例がある
	for _, c := range commands {
		if examples[c.name] == "" || shorts[c.name] == "" {
			t.Errorf("%s has no example or no short summary", c.name)
		}
	}
}

func runArgs(args ...string) (string, string, int) {
	var out, errb bytes.Buffer
	rc := Main(args, &out, &errb)
	return out.String(), errb.String(), rc
}

// 位置引数の数が決まっているコマンドに余った語は、黙って捨てずに使い方の誤り（2）にする。
// 名前をいくつも受け取るコマンド（def）は、そのまま全部に答える
func TestSurplusArguments(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"callers", "a", "b"},
		{"search", "--", "-1", "--limit", "2"},
		{"read", "a.c:1", "b.c:1"},
		{"path", "a", "b", "c"},
	} {
		var out, errOut bytes.Buffer
		code := Main(append([]string{"--root", root}, args...), &out, &errOut)
		if code != 2 {
			t.Errorf("%v: exit code = %d, want 2", args, code)
		}
		if !strings.Contains(errOut.String(), args[0]+" takes at most") {
			t.Errorf("%v: stderr = %q", args, errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	Main([]string{"--root", root, "targets", "a.c:1", "m"}, &out, &errOut)
	if strings.Contains(errOut.String(), "takes at most") {
		t.Errorf("targets FILE:LINE MEMBER refused: %q", errOut.String())
	}
}
