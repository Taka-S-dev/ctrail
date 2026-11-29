package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// context が省いた所に書く読み方は、そのまま CLI に渡して動くこと
func TestContextElisionHintRunsInCLI(t *testing.T) {
	dir := t.TempDir()
	var src strings.Builder
	src.WriteString("int big(int a)\n{\n")
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&src, "\ta += %d; /* row%03d */\n", i, i)
	}
	src.WriteString("\treturn a;\n}\n")
	if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Main([]string{"--root", dir, "context", "a.c:1"}, &out, &errOut); code != 0 {
		t.Fatalf("context: code=%d stderr=%q", code, errOut.String())
	}
	m := regexp.MustCompile(`left out \(([a-z]+ \S+)\)`).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("want a hint on the elided lines, got:\n%s", out.String())
	}
	args := append([]string{"--root", dir}, strings.Fields(m[1])...)
	out.Reset()
	errOut.Reset()
	if code := Main(args, &out, &errOut); code != 0 {
		t.Fatalf("the suggested %q fails: code=%d stderr=%q", m[1], code, errOut.String())
	}
	if !strings.Contains(out.String(), "row050") {
		t.Errorf("the suggested %q does not show the elided lines:\n%s", m[1], out.String())
	}
}
