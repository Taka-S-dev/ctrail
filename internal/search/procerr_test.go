package search

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// tags が読めない（無い）ときの rg の失敗を、一致の無い成功にしない。
func TestSymbolNameSearchMissingTagsFails(t *testing.T) {
	requireRg(t)
	hits, _, err := CtagsSearchSymbolNames(context.Background(), "recipe", t.TempDir(), "", false, 50, "")
	if err == nil {
		t.Fatalf("missing tags returned a successful result: %+v", hits)
	}
}

// 呼び出し元の取り消しは ctx のエラーとして返す。
func TestSymbolNameSearchCanceledFails(t *testing.T) {
	requireRg(t)
	dir := writeTestTags(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := CtagsSearchSymbolNames(ctx, "recipe", dir, "", false, 50, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled symbol search: err=%v, want context.Canceled", err)
	}
}

// 一致が無いこと（rg の終了コード 1）と、件数の上限で自分が止めたことは失敗ではない。
func TestSymbolNameSearchNoMatchAndLimitAreNotErrors(t *testing.T) {
	requireRg(t)
	dir := writeTestTags(t)
	hits, truncated, err := CtagsSearchSymbolNames(context.Background(), "no_such_symbol_xyz", dir, "", false, 50, "")
	if err != nil || len(hits) != 0 || truncated {
		t.Fatalf("no match: hits=%d truncated=%v err=%v, want empty without error", len(hits), truncated, err)
	}
	if _, _, err := CtagsSearchSymbolNames(context.Background(), "recipe", dir, "", false, 1, ""); err != nil {
		t.Fatalf("stopping at the limit reported as failure: %v", err)
	}
}

// 定義の近い順の探索で、どのレベルも見つけられず、探せなかったレベルがあれば、その失敗を返す。
func TestCollectNearestReportsLevelFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := make(chan levelResult, 2)
	boom := errors.New("rg failed")
	ch <- levelResult{level: 0, err: boom}
	ch <- levelResult{level: 1}
	if hits, err := collectNearest(ctx, cancel, ch, 2, time.Now()); !errors.Is(err, boom) {
		t.Fatalf("collectNearest = %v, %v; want the level's failure", hits, err)
	}
}

// 打ち切り（呼び出し元の ctx）は「定義なし」ではなく ctx のエラー。
func TestCollectNearestReturnsCtxErrOnCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ch := make(chan levelResult, 2) // どのレベルも返らない
	if _, err := collectNearest(ctx, cancel, ch, 2, time.Now()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("collectNearest after deadline: err=%v, want context.DeadlineExceeded", err)
	}
}

// 対応する .c を探す rg が失敗したら、その失敗を返す（無いことと区別する）。
func TestSiblingSourceSearchFailureIsReported(t *testing.T) {
	requireRg(t)
	root := filepath.Join(t.TempDir(), "missing")
	if files, err := findSiblingCFiles(context.Background(), root, []string{filepath.Join(root, "x.h")}); err == nil {
		t.Fatalf("rg on a missing root returned %v without error", files)
	}
}

// 実績のある回り道（出力をファイルに受ける起動）で global が失敗したら、ヒットなしにしない。
func TestGlobalFallbackFailureIsNotNoHits(t *testing.T) {
	oldT, oldV := _globalTransport.Load(), _transportVerified.Load()
	t.Cleanup(func() {
		_globalTransport.Store(oldT)
		_transportVerified.Store(oldV)
	})
	loadPersistedTransport() // 前の起動の記録を先に読ませ、下の設定を上書きさせない
	_globalTransport.Store(_transportFile)
	_transportVerified.Store(true)
	bin := filepath.Join(t.TempDir(), "no-such-global.exe")
	out, handled, err := runGlobalSticky(context.Background(), bin, t.TempDir(), "main", "-xd")
	if !handled || err == nil {
		t.Fatalf("failed global through the file route: out=%q handled=%v err=%v, want handled with error", out, handled, err)
	}
}
