package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

func writeTreeFile(t *testing.T, path, body string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if !at.IsZero() {
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

// gtags の無いツリーでも、tags より新しいソースがあれば注意し、状態にも出す。
func TestCtagsOnlyStaleIndexWarns(t *testing.T) {
	dir := t.TempDir()
	writeTreeFile(t, filepath.Join(dir, "tags"), "!_TAG_FILE_FORMAT\t2\t/extended/\n", time.Now().Add(-time.Hour))
	writeTreeFile(t, filepath.Join(dir, "a.c"), "int added(void) { return 0; }\n", time.Time{})
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := e.StaleWarning()
	if !strings.Contains(w, "ctags") {
		t.Fatalf("ctags-only stale index produced no ctags warning: %q", w)
	}
	if !e.IndexStale() {
		t.Error("IndexStale should report the stale tags")
	}
	s := e.Status()
	if !s.Ctags.Stale || s.Ctags.Freshness != "stale" {
		t.Errorf("status should show stale ctags, got %+v", s.Ctags)
	}
	if s.Gtags.Indexed || s.Gtags.Freshness != "" {
		t.Errorf("no gtags index, got %+v", s.Gtags)
	}
}

// GTAGS は新しく tags だけが古い組み合わせでも、ctags の注意を出す。逆に両方新しければ空。
func TestStaleWarningNamesTheStaleBackend(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	writeTreeFile(t, filepath.Join(dir, "a.c"), "int a(void) { return 0; }\n", now.Add(-30*time.Minute))
	writeTreeFile(t, filepath.Join(dir, "GTAGS"), "x", now.Add(-10*time.Minute))
	writeTreeFile(t, filepath.Join(dir, "tags"), "!_TAG_FILE_FORMAT\t2\t/extended/\n", now.Add(-time.Hour))
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := e.StaleWarning()
	if !strings.Contains(w, "ctags index") || strings.Contains(w, "gtags") {
		t.Fatalf("want only the ctags index named, got %q", w)
	}
	if e.gtagsStale() {
		t.Error("gtags is newer than the sources and must not be stale")
	}
	s := e.Status()
	if s.Gtags.Freshness != "fresh" || s.Ctags.Freshness != "stale" {
		t.Errorf("freshness per backend: gtags=%q ctags=%q", s.Gtags.Freshness, s.Ctags.Freshness)
	}

	// tags を作り直せば（時刻が変われば）控えを使わずに判定し直し、注意は消える
	writeTreeFile(t, filepath.Join(dir, "tags"), "!_TAG_FILE_FORMAT\t2\t/extended/\n", now)
	if w := e.StaleWarning(); w != "" {
		t.Fatalf("want no warning after the tags file was rebuilt, got %q", w)
	}
}

// 同じ Engine で索引を作り直したら、メンバーの持ち主の控え（「無い」も）を捨てる。
// 無い → 1 つ → 複数 → 1 つ の移り変わりを、どれも作り直しの直後から答える。
func TestUniqueOwnerFollowsIndexRebuild(t *testing.T) {
	if _, _, ok := findCtagsBin(); !ok {
		t.Skip("ctags not installed")
	}
	dir := t.TempDir()
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rebuild := func() {
		t.Helper()
		r := e.Index(ctx, IndexOptions{Ctags: true}, nil)
		for _, s := range r.Steps {
			if !s.OK {
				t.Fatalf("ctags: %s", s.Message)
			}
		}
	}
	if o := e.uniqueOwner("audit_member"); o != "" {
		t.Fatalf("setup: owner %q before any struct exists", o)
	}

	writeTreeFile(t, filepath.Join(dir, "a.h"), "struct audit_a { int audit_member; };\n", time.Time{})
	rebuild()
	if o := e.uniqueOwner("audit_member"); o != "audit_a" {
		t.Fatalf("cached absence survived the index build: owner=%q", o)
	}

	writeTreeFile(t, filepath.Join(dir, "b.h"), "struct audit_b { int audit_member; };\n", time.Time{})
	rebuild()
	if o := e.uniqueOwner("audit_member"); o != "" {
		t.Fatalf("a member held by two structs must have no unique owner, got %q", o)
	}

	if err := os.Remove(filepath.Join(dir, "a.h")); err != nil {
		t.Fatal(err)
	}
	rebuild()
	if o := e.uniqueOwner("audit_member"); o != "audit_b" {
		t.Fatalf("want audit_b once it is the only holder again, got %q", o)
	}
}

// 控えを作っている間に索引の世代が変わったら、その答えは控えない。
func TestDerivedCacheSkipsAnswerFromOldGeneration(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := e.derivedGen()
	search.BumpIndexGen(e.Root) // 作っている間に索引が作り直された
	e.derivedGen()
	if v := e.storeDerived(&e.owners, g, "m", "old_owner"); v != "old_owner" {
		t.Fatalf("storeDerived should hand back the value, got %v", v)
	}
	if _, ok := e.owners.Load("m"); ok {
		t.Fatal("an answer built for the previous generation was cached")
	}
}

// 控えを引く・書き足す・捨てるが同時に起きても競合しない（`go test -race` 向け）。
func TestDerivedCacheConcurrentWithRebuilds(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				g := e.derivedGen()
				e.storeDerived(&e.owners, g, "m", "o")
				e.owners.Load("m")
				if i == 0 && j%10 == 0 {
					search.BumpIndexGen(e.Root)
				}
			}
		}(i)
	}
	wg.Wait()
}
