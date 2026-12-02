package cli

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestAddElapsedMS(t *testing.T) {
	got := string(addElapsedMS([]byte("{\n  \"scope\": \"x\",\n  \"elapsed\": \"1.569s\"\n}\n")))
	if !strings.Contains(got, `"elapsed": "1.569s"`) || !strings.Contains(got, `"elapsed_ms": 1569`) || !strings.HasSuffix(got, "}\n") {
		t.Errorf("got %q", got)
	}
	for _, in := range []string{"[1, 2]\n", "{\"a\": 1}\n", "{\"elapsed\": \"soon\"}\n"} {
		if got := string(addElapsedMS([]byte(in))); got != in {
			t.Errorf("%q changed to %q", in, got)
		}
	}
}

func TestIsBrokenPipe(t *testing.T) {
	if !isBrokenPipe(&os.PathError{Op: "write", Path: "/dev/stdout", Err: syscall.EPIPE}) {
		t.Error("EPIPE is a broken pipe")
	}
	if isBrokenPipe(errors.New("disk full")) {
		t.Error("other errors are not")
	}
}

// 位置引数の DIR を取るコマンドも --dir を、--top のコマンドも --limit を受ける
func TestFlagAliases(t *testing.T) {
	for _, args := range [][]string{{"hubs", "-h"}, {"unused", "-h"}, {"structure", "-h"}} {
		out, _, _ := runArgs(args...)
		if !strings.Contains(out, "--dir DIR") {
			t.Errorf("%v has no --dir:\n%s", args, out)
		}
	}
	for _, args := range [][]string{{"hubs", "-h"}, {"path", "-h"}} {
		out, _, _ := runArgs(args...)
		if !strings.Contains(out, "--limit N") {
			t.Errorf("%v has no --limit:\n%s", args, out)
		}
	}
}
