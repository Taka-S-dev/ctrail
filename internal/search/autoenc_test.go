package search

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/text/encoding/japanese"
)

// ASCII でない文字を符号化の指定なしに探すと、UTF-8 のほか Shift-JIS と EUC-JP のファイルも読む
func TestSearchFindsJapaneseInLegacyEncodings(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	sjis, _ := japanese.ShiftJIS.NewEncoder().String("/* メモリ確保 */\n")
	euc, _ := japanese.EUCJP.NewEncoder().String("/* 確保できない */\n")
	for name, body := range map[string]string{"s.c": sjis, "e.c": euc, "u.c": "/* 確保 */\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := Search(context.Background(), Options{Pattern: "確保", Dir: root, ContextLines: -1})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range ms {
		got[filepath.Base(m.File)] = m.Encoding
	}
	if len(got) != 3 || got["s.c"] != "sjis" || got["e.c"] != "euc-jp" || got["u.c"] != "" {
		t.Errorf("files and encodings: %v", got)
	}
}

// パスの順に上限まで読むとき、UTF-8 で上限に届いても、パスの順で前にある Shift-JIS の
// 当たりを落とさない
func TestSortedSearchMergesEncodings(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	sjis, _ := japanese.ShiftJIS.NewEncoder().String("/* 確保 */\n")
	files := map[string]string{"a.c": sjis, "b.c": "/* 確保 */\n/* 確保 */\n"}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h, err := SearchHits(context.Background(), Options{Pattern: "確保", Dir: root, ContextLines: -1, SortPath: true, MaxResults: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Matches) != 2 || filepath.Base(h.Matches[0].File) != "a.c" || h.Matches[0].Encoding != "sjis" || !h.Truncated {
		t.Errorf("first hits by path: %+v truncated=%v", h.Matches, h.Truncated)
	}
}
