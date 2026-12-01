package cli

import (
	"bytes"
	"strings"
	"testing"
)

// stack は貼られた文が空なら、使い方の誤りにする（標準入力を待ったまま黙らない）
func TestStackNeedsText(t *testing.T) {
	old := stdin
	t.Cleanup(func() { stdin = old })
	stdin = strings.NewReader("  \n")
	var out, errOut bytes.Buffer
	if code := Main([]string{"--root", t.TempDir(), "stack"}, &out, &errOut); code != 2 {
		t.Errorf("exit code = %d, want 2 (stderr %q)", code, errOut.String())
	}
	if code := Main([]string{"--root", t.TempDir(), "stack", "foo", "--order", "sideways"}, &out, &errOut); code != 2 {
		t.Errorf("--order sideways: exit code = %d, want 2", code)
	}
}
