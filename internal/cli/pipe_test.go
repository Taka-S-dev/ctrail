package cli

import (
	"bytes"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// runPiped は Main の標準出力をパイプにして動かす（シェルから呼ぶエージェントと同じ）。
func runPiped(t *testing.T, args ...string) (string, string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	var errOut bytes.Buffer
	Main(args, w, &errOut)
	w.Close()
	return <-done, errOut.String()
}

// 出力先がパイプで上限を決めていなければ、文章の答えを 24000 文字で切り、stderr でも言う。
// --max-chars 0（か CTRAIL_MAX_CHARS=0）なら全部
func TestPipeGetsADefaultCap(t *testing.T) {
	t.Setenv("CTRAIL_MAX_CHARS", "")
	os.Unsetenv("CTRAIL_MAX_CHARS")
	dir := t.TempDir()
	var src strings.Builder
	for i := 0; i < 3000; i++ {
		src.WriteString("int value_of_some_long_name_here = compute_something(i, j, k);\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "big.c"), []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut := runPiped(t, "--root", dir, "read", "big.c:1-3000")
	if n := utf8.RuneCountInString(out); n > PipeMaxChars {
		t.Errorf("got %d characters through a pipe, want <= %d", n, PipeMaxChars)
	}
	if !strings.Contains(out, "--max-chars 0 prints all") || !strings.Contains(errOut, "the default when stdout is a pipe") {
		t.Errorf("want the cut said in the answer and on stderr; stderr=%q tail=%q", errOut, out[len(out)-300:])
	}
	all, _ := runPiped(t, "--root", dir, "read", "big.c:1-3000", "--max-chars", "0")
	if utf8.RuneCountInString(all) <= PipeMaxChars || strings.Contains(all, "output cut at") {
		t.Errorf("--max-chars 0 must print everything (got %d characters)", utf8.RuneCountInString(all))
	}
	t.Setenv("CTRAIL_MAX_CHARS", "0")
	if env, _ := runPiped(t, "--root", dir, "read", "big.c:1-3000"); strings.Contains(env, "output cut at") {
		t.Error("CTRAIL_MAX_CHARS=0 must print everything")
	}
}

// context は自分で上限に収める（本体から縮める）。パイプの既定の上限で縮めたときも、
// ほかのコマンドと同じく stderr で言う
func TestPipeCapOnContextIsSaid(t *testing.T) {
	var out, notes bytes.Buffer
	max, asJSON := PipeMaxChars, false
	c := &call{name: "context", fs: flag.NewFlagSet("context", flag.ContinueOnError), maxChars: &max, asJSON: &asJSON, implicitMax: true, out: &out, notes: &notes}
	full := strings.Repeat("a body line\n", 10)
	if err := c.emit(nil, func() string { return c.shortenedTo(full[:24], full) }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notes.String(), "the default when stdout is a pipe") {
		t.Errorf("want the cut said on stderr, got %q", notes.String())
	}
	var out2, notes2 bytes.Buffer
	c2 := &call{name: "context", fs: flag.NewFlagSet("context", flag.ContinueOnError), maxChars: &max, asJSON: &asJSON, implicitMax: true, out: &out2, notes: &notes2}
	if err := c2.emit(nil, func() string { return c2.shortenedTo(full, full) }); err != nil {
		t.Fatal(err)
	}
	if notes2.Len() != 0 {
		t.Errorf("nothing was cut, but stderr says %q", notes2.String())
	}
}
