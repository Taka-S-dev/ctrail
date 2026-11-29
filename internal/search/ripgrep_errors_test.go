package search

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/model"
)

// needleTree は needle を3行ずつ持つファイルを n 個置いたツリー。
func needleTree(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	SetExcludes(dir, nil)
	for i := 0; i < n; i++ {
		write(t, filepath.Join(dir, fmt.Sprintf("%d.c", i)), "needle\nneedle\nneedle\n")
	}
	return dir
}

// キャンセルされた検索は「0件」ではなく、キャンセルとして返る
func TestSearchReportsCancel(t *testing.T) {
	requireRg(t)
	dir := needleTree(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ms, err := Search(ctx, Options{Dir: dir, Pattern: "needle"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Search after cancel = %d matches, err %v; want context.Canceled", len(ms), err)
	}
	err = SearchStream(ctx, Options{Dir: dir, Pattern: "needle"}, func(model.Match) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SearchStream after cancel: err %v; want context.Canceled", err)
	}
}

// 期限切れも区別できる（呼び出し側は「時間切れ」と「無い」を言い分けたい）
func TestSearchReportsDeadline(t *testing.T) {
	requireRg(t)
	dir := needleTree(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	<-ctx.Done()
	if _, err := Search(ctx, Options{Dir: dir, Pattern: "needle"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Search after deadline: err %v; want context.DeadlineExceeded", err)
	}
}

// rg の終了コード 1（一致なし）だけが正常な0件
func TestSearchNoMatchIsNotError(t *testing.T) {
	requireRg(t)
	dir := needleTree(t, 1)
	ms, err := Search(context.Background(), Options{Dir: dir, Pattern: "haystack"})
	if err != nil || len(ms) != 0 {
		t.Fatalf("Search(no match) = %d, %v; want 0, nil", len(ms), err)
	}
	if err := SearchStream(context.Background(), Options{Dir: dir, Pattern: "haystack"}, func(model.Match) error { return nil }); err != nil {
		t.Fatalf("SearchStream(no match) = %v; want nil", err)
	}
}

// 不正な正規表現は失敗として返り、rg の言い分（stderr）が付く
func TestSearchStreamReportsInvalidRegex(t *testing.T) {
	requireRg(t)
	dir := needleTree(t, 1)
	err := SearchStream(context.Background(), Options{Dir: dir, Pattern: "[", Regex: true}, func(model.Match) error { return nil })
	if err == nil {
		t.Fatal("invalid regex reported as a successful empty stream")
	}
	if !strings.Contains(err.Error(), "regex") {
		t.Errorf("error should carry rg's message: %v", err)
	}
	if _, err := Search(context.Background(), Options{Dir: dir, Pattern: "[", Regex: true}); err == nil {
		t.Fatal("invalid regex reported as a successful empty search")
	}
}

// stderr は上限まで。巨大な診断で応答が膨らまない
func TestRgStderrIsBounded(t *testing.T) {
	var b limitedBuffer
	big := strings.Repeat("x", rgStderrMax*3)
	if n, err := b.Write([]byte(big)); n != len(big) || err != nil {
		t.Fatalf("Write = %d, %v; want all bytes accepted", n, err)
	}
	if got := b.String(); len(got) > rgStderrMax+len("...") {
		t.Errorf("stderr kept %d bytes; want at most %d", len(got), rgStderrMax)
	}
}

// callback の独自エラーは握りつぶさない。ErrStop だけが意図した停止
func TestSearchStreamCallbackErrors(t *testing.T) {
	requireRg(t)
	dir := needleTree(t, 2)
	mine := errors.New("client went away")
	err := SearchStream(context.Background(), Options{Dir: dir, Pattern: "needle"}, func(model.Match) error { return mine })
	if !errors.Is(err, mine) {
		t.Fatalf("SearchStream callback error = %v; want %v", err, mine)
	}
	n := 0
	err = SearchStream(context.Background(), Options{Dir: dir, Pattern: "needle"}, func(model.Match) error {
		n++
		return ErrStop
	})
	if err != nil || n != 1 {
		t.Fatalf("SearchStream with ErrStop = %v after %d calls; want nil after 1", err, n)
	}
}

// MaxResults は全体の件数。rg の --max-count（ファイルごと）ではない
func TestSearchMaxResultsIsGlobal(t *testing.T) {
	requireRg(t)
	dir := needleTree(t, 3)
	h, err := SearchHits(context.Background(), Options{Dir: dir, Pattern: "needle", MaxResults: 2, ContextLines: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Matches) != 2 || !h.Truncated {
		t.Fatalf("MaxResults=2 returned %d matches, truncated=%v; want 2, true", len(h.Matches), h.Truncated)
	}
	// 上限ちょうどに収まったときは切っていない
	h, err = SearchHits(context.Background(), Options{Dir: dir, Pattern: "needle", MaxResults: 9, ContextLines: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Matches) != 9 || h.Truncated {
		t.Fatalf("MaxResults=9 over 9 matches returned %d, truncated=%v; want 9, false", len(h.Matches), h.Truncated)
	}
}

// ファイルごとの上限で切ったことも分かる。ちょうど上限の数しか無いファイルは切っていない
func TestSearchMaxPerFileReportsTruncation(t *testing.T) {
	requireRg(t)
	dir := needleTree(t, 2)
	h, err := SearchHits(context.Background(), Options{Dir: dir, Pattern: "needle", MaxPerFile: 2, ContextLines: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Matches) != 4 || !h.Truncated {
		t.Fatalf("MaxPerFile=2 returned %d matches, truncated=%v; want 4, true", len(h.Matches), h.Truncated)
	}
	h, err = SearchHits(context.Background(), Options{Dir: dir, Pattern: "needle", MaxPerFile: 3, ContextLines: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Matches) != 6 || h.Truncated {
		t.Fatalf("MaxPerFile=3 returned %d matches, truncated=%v; want 6, false", len(h.Matches), h.Truncated)
	}
}

// 全体の上限で止めても、最後に返すヒットの後ろの行は付く
func TestSearchMaxResultsKeepsTrailingContext(t *testing.T) {
	requireRg(t)
	dir := t.TempDir()
	SetExcludes(dir, nil)
	write(t, filepath.Join(dir, "a.c"), "needle\nafter\nneedle\n")
	h, err := SearchHits(context.Background(), Options{Dir: dir, Pattern: "needle", MaxResults: 1, ContextLines: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Matches) != 1 || !h.Truncated {
		t.Fatalf("got %d matches, truncated=%v; want 1, true", len(h.Matches), h.Truncated)
	}
	sn := h.Matches[0].Snippet
	if len(sn) < 2 || sn[len(sn)-1].Text != "after" {
		t.Errorf("snippet = %+v; want the line after the hit", sn)
	}
}
