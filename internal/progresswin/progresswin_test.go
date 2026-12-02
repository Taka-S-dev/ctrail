package progresswin

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// テストの中では窓を開かない。
func TestNoWindowUnderTest(t *testing.T) {
	if why := Open(t.TempDir(), time.Now()); !strings.Contains(why, "go test") {
		t.Fatalf("Open under go test = %q, want it refused", why)
	}
}

func TestShellJoinQuotes(t *testing.T) {
	if got := shellJoin([]string{"/a b/ctrail", "it's"}); got != `'/a b/ctrail' 'it'\''s'` {
		t.Fatalf("got %s", got)
	}
	if got := wtEscape(`C:\a;b`); got != `C:\a\;b` {
		t.Fatalf("got %s", got)
	}
}

// Windows Terminal が無いときの開き方は、シェル（cmd.exe）を通さず ctrail を直接起動する。
// ルートのパスの & や | が命令として読まれないため。
func TestFallbackDoesNotUseAShell(t *testing.T) {
	root := `C:\a&calc\b|x`
	for _, c := range candidates(`C:\bin\ctrail.exe`, []string{"--root", root}) {
		base := strings.ToLower(filepath.Base(c.Path))
		if base == "cmd.exe" || base == "cmd" || base == "sh" || base == "bash" || base == "powershell.exe" {
			t.Fatalf("window opened through a shell: %v", c.Args)
		}
		if runtime.GOOS == "darwin" {
			// Terminal は sh の 1 行を受け取るので、ルートは ' で囲んで 1 語として入る
			if !strings.Contains(c.Args[2], appleQuote(shellJoin([]string{root}))) {
				t.Fatalf("root not quoted as one word: %v", c.Args)
			}
			continue
		}
		if c.Args[len(c.Args)-1] != root {
			t.Fatalf("root not passed as one argument: %v", c.Args)
		}
	}
}

// Linux では、引数を読み直す端末（x-terminal-emulator、konsole）を候補にしない。
func TestNoReparsingTerminals(t *testing.T) {
	src, err := os.ReadFile("progresswin.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"x-terminal-emulator"`, `{"konsole"`} {
		if strings.Contains(string(src), bad) {
			t.Fatalf("%s is still a candidate", bad)
		}
	}
}
