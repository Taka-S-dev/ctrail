package engine

import (
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

func withFoldCase(t *testing.T, fold bool) {
	t.Helper()
	old := search.PathsFoldCase
	search.PathsFoldCase = fold
	t.Cleanup(func() { search.PathsFoldCase = old })
}

// 大文字小文字を区別するファイルシステムでは、大文字小文字だけが違うパスを
// どの比較でも別のファイルにする。区別しないファイルシステムでは同じファイル。
func TestPathComparisonsKeepCaseOnCaseSensitiveFS(t *testing.T) {
	withFoldCase(t, false)
	if exactFile("src/A.c", "src/a.c") {
		t.Error("exactFile: src/A.c and src/a.c treated as one file")
	}
	if sameFile("src/A.c", "a.c") {
		t.Error("sameFile: src/A.c matched the suffix a.c")
	}
	if !sameFile("src/A.c", "A.c") {
		t.Error("sameFile: src/A.c did not match its own suffix A.c")
	}
	if underDir("/repo/Src/a.c", "/repo/src") {
		t.Error("underDir: /repo/Src/a.c counted as under /repo/src")
	}
	if locKey("/repo/A.c", 3) == locKey("/repo/a.c", 3) {
		t.Error("locKey: /repo/A.c and /repo/a.c share one key")
	}

	withFoldCase(t, true)
	if !exactFile("src/A.c", "src/a.c") || !sameFile("src/A.c", "a.c") || !underDir("/repo/Src/a.c", "/repo/src") {
		t.Error("case-insensitive file system: paths differing only in case should be the same file")
	}
	if locKey("/repo/A.c", 3) != locKey("/repo/a.c", 3) {
		t.Error("case-insensitive file system: locKey differs by case")
	}
}
