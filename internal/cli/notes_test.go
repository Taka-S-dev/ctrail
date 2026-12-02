package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 木の中の設定の値（ここでは "func" の名前）に逃がしの列があっても、stderr にそのまま
// 送らない（端末の色や題名を書き換えられる）
func TestConfigWarningsHaveNoControlCharacters(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte("int x(void){return 0;}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".ctrail"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{"locks":[{"func":"x\u001b[31mred\u0007","op":"bad","zz":1}],"exlude\u001b]0;t":[]}`
	if err := os.WriteFile(filepath.Join(dir, ".ctrail", "config.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	Main([]string{"--root", dir, "read", "a.c"}, &out, &errOut)
	s := errOut.String()
	if !strings.Contains(s, "locks") {
		t.Fatalf("want the config warnings, got %q", s)
	}
	if strings.ContainsAny(s, "\x1b\x07") {
		t.Errorf("control characters reached stderr: %q", s)
	}
}

// printableText は改行とタブを残し、ほかの制御文字を ? にする
func TestPrintableText(t *testing.T) {
	if got := printableText("a\tb\nc\x1b[1m\u009b"); got != "a\tb\nc?[1m?" {
		t.Errorf("got %q", got)
	}
}
