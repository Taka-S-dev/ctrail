package search

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 鮮度の判定は使い回す。「古くない」は少しの間だけ、「古い」は索引を作り直すまで。
// CLI は呼ぶたびに起動し直すので、控えはプロセスをまたいで読めること。
func TestGtagsStaleReusesItsMemo(t *testing.T) {
	dir := t.TempDir()
	gtags := filepath.Join(dir, "GTAGS")
	src := filepath.Join(dir, "a.c")
	if err := os.WriteFile(gtags, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("int x;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	setTime := func(p string, at time.Time) {
		t.Helper()
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	setTime(src, now.Add(-2*time.Hour))
	setTime(gtags, now.Add(-time.Hour))
	newProcess := func() { _staleMemos.Delete(staleKey(dir)) }
	t.Cleanup(func() { _ = os.Remove(staleMemoPath(staleMemoKey(dir, "GTAGS"))) })

	if stale, ok := GtagsStale(dir); !ok || stale {
		t.Fatalf("want fresh, got stale=%v indexed=%v", stale, ok)
	}
	setTime(src, now) // 編集
	newProcess()
	if stale, _ := GtagsStale(dir); stale {
		t.Fatal("want the fresh answer reused from the memo within the window")
	}

	// 期限の切れた控えは走査し直す
	m, _ := loadStaleMemo(dir, "GTAGS")
	m.CheckedAt = now.Add(-2 * _staleFreshFor).UnixNano()
	storeStaleMemo(dir, "GTAGS", m)
	newProcess()
	if stale, _ := GtagsStale(dir); !stale {
		t.Fatal("want an expired memo checked again")
	}

	// 「古い」は同じ索引の間ずっと使う
	setTime(src, now.Add(-2*time.Hour))
	newProcess()
	if stale, _ := GtagsStale(dir); !stale {
		t.Fatal("want the stale answer kept until the index changes")
	}

	// 索引を作り直すと（GTAGS の時刻が変わると）控えは使わない
	setTime(gtags, now.Add(time.Minute))
	if stale, _ := GtagsStale(dir); stale {
		t.Fatal("want a rebuilt index judged again")
	}
}

// 索引が古いと参照の行がずれる。コードの中に語があるかで絞る前に直さないと、
// 正しい呼び出しまで落ちる。
func TestResolveRefSitesHealsDriftedLines(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.c")
	src := "/* added */\n/* added */\nint caller(void)\n{\n    return target(1);\n}\n"
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// 索引を作ったときは 3 行目だった
	sites := ResolveRefSites([]DefHit{{File: file, Line: 3, Text: "return target(1);"}}, "target")
	if len(sites) != 1 || sites[0].CallLine != 5 || sites[0].Func != "caller" {
		t.Fatalf("want the call found again at line 5 in caller, got %+v", sites)
	}
}
