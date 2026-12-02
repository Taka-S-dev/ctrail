package progresswin

import (
	"os"
	"path/filepath"
	"testing"
)

// "progress_window" は JSON の false のほか、引用符の付いた "false" や "no" でも窓を止める
func TestConfigOff(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".ctrail"), 0o755); err != nil {
		t.Fatal(err)
	}
	for v, off := range map[string]bool{`false`: true, `"false"`: true, `"no"`: true, `true`: false, `"maybe"`: false} {
		if err := os.WriteFile(filepath.Join(root, ".ctrail", "config.json"), []byte(`{"progress_window": `+v+`}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := configOff(root); got != off {
			t.Errorf("progress_window %s: off=%v, want %v", v, got, off)
		}
	}
}
