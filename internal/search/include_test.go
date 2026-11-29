package search

import (
	"os"
	"path/filepath"
	"testing"
)

// 同じ名前のヘッダが何個もあるとき、どれを選ぶかが入力の順に依らず、
// インクルード元に近いものになること。
func TestHeaderSuffixIndexPick(t *testing.T) {
	rels := []string{
		"src/port/win32/config.h",
		"contrib/foo/config.h",
		"src/include/config.h",
		"src/backend/utils/config.h",
		"config.h.in/x.h",
		"src/include/storage/lwlock.h",
	}
	// 入力の順を変えても同じ答えになる
	orders := [][]string{rels, {rels[3], rels[2], rels[5], rels[0], rels[1], rels[4]}}
	for _, order := range orders {
		x := newHeaderSuffixIndex(append([]string(nil), order...))
		for _, tc := range []struct {
			suffix, from, want string
		}{
			// 共有するフォルダが最も深いもの
			{"config.h", "src/backend/utils/adt/x.c", "src/backend/utils/config.h"},
			{"config.h", "contrib/foo/bar.c", "contrib/foo/config.h"},
			// 共有の深さが同じ（src/ まで）なら短いパス
			{"config.h", "src/bin/psql/x.c", "src/include/config.h"},
			// インクルード元が分からなければ短いパス、同じ長さなら名前順
			{"config.h", "", "contrib/foo/config.h"},
			{"storage/lwlock.h", "src/backend/x.c", "src/include/storage/lwlock.h"},
		} {
			got, ok := x.pick(tc.suffix, tc.from)
			if !ok || got != tc.want {
				t.Errorf("pick(%q, %q) = %q, %v; want %q", tc.suffix, tc.from, got, ok, tc.want)
			}
		}
		if _, ok := x.pick("missing.h", "a.c"); ok {
			t.Error("missing.h should not resolve")
		}
	}
}

// GetFileIncludes で、隣に無い "config.h" が近いフォルダのものに解決されること。
func TestGetFileIncludesQuotedPrefersNearest(t *testing.T) {
	requireRg(t)
	dir := t.TempDir()
	for _, p := range []string{"a/config.h", "lib/sub/config.h", "lib/x/config.h", "zz/config.h"} {
		writeMkdir(t, filepath.Join(dir, p), "\n")
	}
	src := filepath.Join(dir, "lib", "sub", "deep", "main.c")
	writeMkdir(t, src, "#include \"config.h\"\n")
	nodes, err := GetFileIncludes(src, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].ID != "lib/sub/config.h" {
		t.Fatalf("got %+v, want lib/sub/config.h", nodes)
	}
}

func writeMkdir(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, path, content)
}
