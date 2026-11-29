package search

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// 拡張子ごとに、鮮度・#include を読むか・<...> の候補になるかを、実際の機能を通して
// 確かめる。分類の表（srckind.go）と機能の動きが食い違っていれば落ちる。
func TestSourceExtensionsByFeature(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg not installed")
	}
	for _, tc := range []struct {
		ext                        string
		stale, readsInc, incTarget bool
	}{
		{".c", true, true, false},
		{".cc", true, true, false},
		{".cpp", true, true, false},
		{".cxx", true, true, false},
		{".h", true, true, true},
		{".hh", true, true, true},
		{".hpp", true, true, true},
		{".hxx", true, true, true},
		{".H", true, true, true},
		{".inc", false, true, true},
		{".inl", false, true, true},
		{".txt", false, false, false},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			if got := CountsForStaleness("x" + tc.ext); got != tc.stale {
				t.Errorf("CountsForStaleness = %v, want %v", got, tc.stale)
			}

			// 鮮度: 古い GTAGS の横に、その拡張子の新しいファイルを置く
			dir := t.TempDir()
			SetExcludes(dir, nil)
			idx := filepath.Join(dir, "GTAGS")
			writeMkdir(t, idx, "index")
			writeMkdir(t, filepath.Join(dir, "x"+tc.ext), "int x;\n")
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(idx, old, old); err != nil {
				t.Fatal(err)
			}
			stale, ok := gtagsSourcesNewerThanIndex(dir)
			if !ok || stale != tc.stale {
				t.Errorf("staleness: stale=%v indexed=%v, want stale=%v", stale, ok, tc.stale)
			}

			// #include を読むか（逆向きの表に出るか）と、<...> の候補になるか
			dir = t.TempDir()
			SetExcludes(dir, nil)
			writeMkdir(t, filepath.Join(dir, "base.h"), "/* base */\n")
			writeMkdir(t, filepath.Join(dir, "inc", "target"+tc.ext), "/* t */\n")
			writeMkdir(t, filepath.Join(dir, "user"+tc.ext), "#include \"base.h\"\n")
			writeMkdir(t, filepath.Join(dir, "main.c"), "#include <target"+tc.ext+">\n")
			by, err := IncludersIndex(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(by[FileKey("base.h")]) == 1; got != tc.readsInc {
				t.Errorf("reverse includes from user%s: %v, want %v (%v)", tc.ext, got, tc.readsInc, by)
			}
			if got := len(by[FileKey("inc/target"+tc.ext)]) == 1; got != tc.incTarget {
				t.Errorf("<target%s> resolved: %v, want %v (%v)", tc.ext, got, tc.incTarget, by)
			}
			nodes, err := GetFileIncludes(filepath.Join(dir, "main.c"), dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(nodes) == 1; got != tc.incTarget {
				t.Errorf("forward <target%s>: %v, want %v (%v)", tc.ext, got, tc.incTarget, nodes)
			}
		})
	}
}
