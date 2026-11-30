package search

import (
	"runtime"
	"testing"
)

// withFoldCase はテストの間だけ、大文字小文字を畳むかを切り替える。
func withFoldCase(t *testing.T, fold bool) {
	t.Helper()
	old := PathsFoldCase
	PathsFoldCase = fold
	t.Cleanup(func() { PathsFoldCase = old })
}

// 大文字小文字を区別するファイルシステムでは、A.c と a.c を別のファイルとして扱う。
// 区別しないファイルシステムでは同じファイル。区切りとドライブ文字はどちらでもそろえる。
func TestFileIdentityFollowsCaseSensitivity(t *testing.T) {
	for _, tc := range []struct {
		fold bool
		a, b string
		same bool
	}{
		{false, "src/A.c", "src/a.c", false},
		{false, "/repo/A", "/repo/a", false},
		{false, "src/x/../a.c", "src/a.c", true},
		{false, `c:\src\a.c`, `C:\src\a.c`, true},
		{true, "src/A.c", "src/a.c", true},
		// \ が区切りになるのは Windows だけ
		{true, `C:\Src\A.c`, `c:/src/a.c`, runtime.GOOS == "windows"},
	} {
		withFoldCase(t, tc.fold)
		if got := SamePath(tc.a, tc.b); got != tc.same {
			t.Errorf("fold=%v SamePath(%q, %q) = %v, want %v", tc.fold, tc.a, tc.b, got, tc.same)
		}
	}
}

// 鮮度の判定はルートごとに持つ。大文字小文字だけが違う別のルートで混ざらない。
func TestStaleKeyKeepsCaseOnCaseSensitiveFS(t *testing.T) {
	withFoldCase(t, false)
	if staleKey("/repo/A") == staleKey("/repo/a") {
		t.Fatal("distinct roots /repo/A and /repo/a share one staleness entry")
	}
	withFoldCase(t, true)
	if staleKey("/repo/A") != staleKey("/repo/a") {
		t.Fatal("on a case-insensitive file system the same root got two staleness entries")
	}
}

// 利用者の末尾指定は区切りの境目でだけ合わせ、大文字小文字は同一性と同じ規則にする。
func TestPathHasSuffix(t *testing.T) {
	withFoldCase(t, false)
	for _, tc := range []struct {
		path, suffix string
		want         bool
	}{
		{"lib/foo.c", "foo.c", true},
		{"lib/foo.c", "lib/foo.c", true},
		{"lib/myfoo.c", "foo.c", false},
		{"lib/Foo.c", "foo.c", false},
		{"lib/foo.c", "", false},
	} {
		if got := PathHasSuffix(tc.path, tc.suffix); got != tc.want {
			t.Errorf("PathHasSuffix(%q, %q) = %v, want %v", tc.path, tc.suffix, got, tc.want)
		}
	}
	withFoldCase(t, true)
	if !PathHasSuffix("lib/Foo.c", "foo.c") {
		t.Error("case-insensitive file system: lib/Foo.c should end with foo.c")
	}
}
