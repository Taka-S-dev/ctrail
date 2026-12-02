package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/text/encoding/japanese"
)

// 日本語のメッセージ: Shift-JIS / EUC-JP のファイルも、--enc を渡さずに search と logsite で
// 見つかる。logsite は空白の無い日本語の文も断片にして探す
func TestJapaneseTextInLegacyEncodings(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	write := func(rel string, body []byte) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sjis, err := japanese.ShiftJIS.NewEncoder().String("void sjisfunc(void)\n{\n\telog(ERROR, \"メモリ確保に失敗しました\");\n}\n")
	if err != nil {
		t.Fatal(err)
	}
	euc, err := japanese.EUCJP.NewEncoder().String("void eucfunc(void)\n{\n\telog(WARNING, \"ファイルを開けません: %s\", path);\n}\n")
	if err != nil {
		t.Fatal(err)
	}
	write("src/sjis.c", []byte(sjis))
	write("src/euc.c", []byte(euc))
	write("src/u8.c", []byte("void u8func(void)\n{\n\telog(LOG, \"メモリ確保を再試行します\");\n}\n"))
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	r, err := e.Search(ctx, SearchOptions{Pattern: "確保"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, h := range r.Hits {
		got[h.File] = h.Encoding
	}
	if len(got) != 2 || got["src/sjis.c"] != "sjis" || got["src/u8.c"] != "" {
		t.Errorf("search 確保: files and encodings %v, want src/sjis.c (sjis) and src/u8.c (utf-8)", got)
	}

	l, err := e.Logsite(ctx, LogsiteOptions{Text: "ERROR:  メモリ確保に失敗しました"})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Hits) == 0 || l.Hits[0].File != "src/sjis.c" || l.Hits[0].Func != "sjisfunc" {
		t.Fatalf("logsite (sjis): hits %+v, pieces %v, hint %q", l.Hits, l.Pieces, l.Hint)
	}
	l, err = e.Logsite(ctx, LogsiteOptions{Text: "ファイルを開けません: /tmp/x.dat"})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Hits) == 0 || l.Hits[0].File != "src/euc.c" || !l.Hits[0].Full {
		t.Fatalf("logsite (euc-jp): hits %+v, pieces %v, hint %q", l.Hits, l.Pieces, l.Hint)
	}
}
