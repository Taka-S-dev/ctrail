package render

import (
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// index は C/C++ のファイルの数を言い、0 なら違うフォルダかもしれないと言う
func TestIndexSaysFileCount(t *testing.T) {
	steps := []engine.IndexStep{{Index: "gtags", OK: true}, {Index: "ctags", OK: true}}
	got := Index(engine.IndexResult{Steps: steps, Files: &engine.IndexFiles{Sources: 12, Headers: 3}})
	if !strings.Contains(got, "12 C/C++ source file(s) and 3 header(s)") || strings.Contains(got, "warning") {
		t.Errorf("12 files: %q", got)
	}
	got = Index(engine.IndexResult{Steps: steps, Files: &engine.IndexFiles{}})
	if !strings.Contains(got, "warning: no C/C++ files under the root") {
		t.Errorf("no files: %q", got)
	}
}
