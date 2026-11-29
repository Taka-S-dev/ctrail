package search

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 索引のファイルが変われば世代が進み、変わらなければ同じ世代のまま。
func TestIndexGenAdvancesWhenIndexFileChanges(t *testing.T) {
	dir := t.TempDir()
	g0 := IndexGenNow(dir)
	if g0 == 0 {
		t.Fatal("generation must not be 0")
	}
	if g := IndexGenNow(dir); g != g0 {
		t.Fatalf("unchanged index moved the generation: %d -> %d", g0, g)
	}
	for _, name := range []string{"GTAGS", "GRTAGS", "GPATH", "tags"} {
		before := IndexGenNow(dir)
		writeFile(t, filepath.Join(dir, name), "x")
		if g := IndexGenNow(dir); g == before {
			t.Errorf("creating %s did not move the generation", name)
		}
	}
	// 同じ時刻のまま大きさだけ変わっても世代は進む
	p := filepath.Join(dir, "GTAGS")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	before := IndexGenNow(dir)
	writeFile(t, p, "longer content")
	if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if g := IndexGenNow(dir); g == before {
		t.Error("size change with the same mtime did not move the generation")
	}
	// 自分で作り直したときは、印が同じでも進める
	before = IndexGenNow(dir)
	if g := BumpIndexGen(dir); g == before {
		t.Error("BumpIndexGen did not move the generation")
	}
}

// 控えた定義は、索引が外で作り直されたら使わない（索引の世代が違う）。
func TestGtagsDefCacheIgnoresOtherIndexGeneration(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "GTAGS")
	writeFile(t, idx, "generation one")
	key := gtagsCacheKey(dir, "target")
	_gtagsDefCache.Store(key, gtagsDefEntry{hits: []DefHit{{Name: "target", File: "old.c", Line: 42}}, gen: IndexGenNow(dir)})
	t.Cleanup(func() { _gtagsDefCache.Delete(key) })

	// 同じ世代なら控えを返す（控えが効いていること）
	hits, err := gtagsFindDefinitionsRaw(context.Background(), "target", dir)
	if err != nil || len(hits) != 1 || hits[0].File != "old.c" {
		t.Fatalf("same generation should use the cache: hits=%v err=%v", hits, err)
	}

	writeFile(t, idx, "generation two changed")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(idx, later, later); err != nil {
		t.Fatal(err)
	}
	IndexGenNow(dir) // 印を見直す間（_indexGenRecheck）が過ぎたのと同じ
	hits, _ = gtagsFindDefinitionsRaw(context.Background(), "target", dir)
	if len(hits) == 1 && hits[0].File == "old.c" {
		t.Fatal("changed index generation ignored; old cached definition returned")
	}
}

// 全定義の表も、作った後に索引が変われば使わない。
func TestGtagsPreloadedTableIgnoresOtherIndexGeneration(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "GTAGS")
	writeFile(t, idx, "one")
	_gtagsDefsAll.Store(&gtagsDefsSnapshot{dir: dir, gen: IndexGenNow(dir), defs: map[string][]DefHit{}})
	t.Cleanup(func() { _gtagsDefsAll.Store(nil) })
	if !GtagsDefsPreloaded(dir) {
		t.Fatal("table of the current generation should be used")
	}
	writeFile(t, idx, "two, longer")
	IndexGenNow(dir)
	if GtagsDefsPreloaded(dir) {
		t.Fatal("table built before the index changed is still reported as loaded")
	}
}

// 別のプロセスが gtags を作り直したら、前に「無い」と答えた名前も引き直す。
func TestGtagsCachedAbsenceDroppedAfterExternalRebuild(t *testing.T) {
	if _, err := exec.LookPath("gtags"); err != nil {
		t.Skip("gtags not installed")
	}
	dir := t.TempDir()
	SetExcludes(dir, nil)
	src := filepath.Join(dir, "a.c")
	writeFile(t, src, "int old_fn(void) { return 0; }\n")
	gtags := func() {
		t.Helper()
		cmd := exec.Command(resolveGtagsBin())
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("gtags: %v %s", err, out)
		}
	}
	gtags()
	ctx := context.Background()
	if hits, err := GtagsFindDefinitions(ctx, "old_fn", dir); err != nil || len(hits) != 1 {
		t.Skipf("gtags lookups do not work here: hits=%v err=%v", hits, err)
	}
	if hits, err := GtagsFindDefinitions(ctx, "added_fn", dir); err != nil || len(hits) != 0 {
		t.Fatalf("setup: hits=%v err=%v", hits, err)
	}
	refs, err := gtagsRawRefs(ctx, "old_fn", dir)
	if err != nil || len(refs) != 0 {
		t.Fatalf("setup refs: %v %v", refs, err)
	}

	writeFile(t, src, "int old_fn(void) { return 0; }\nint added_fn(void) { return old_fn(); }\n")
	gtags() // 別のプロセスが作り直したのと同じ（このプロセスには知らせない）
	IndexGenNow(dir)

	hits, err := GtagsFindDefinitions(ctx, "added_fn", dir)
	if err != nil || len(hits) != 1 {
		t.Fatalf("cached absence survived an external rebuild: hits=%v err=%v", hits, err)
	}
	refs, err = gtagsRawRefs(ctx, "old_fn", dir)
	if err != nil || len(refs) != 1 {
		t.Fatalf("cached empty references survived an external rebuild: %v %v", refs, err)
	}
}

// GtagsBuildIndex で作り直した直後は、印の見直しの間を待たずに新しい索引で答える。
func TestGtagsBuildIndexDropsCachedAbsenceAtOnce(t *testing.T) {
	if _, err := exec.LookPath("gtags"); err != nil {
		t.Skip("gtags not installed")
	}
	dir := t.TempDir()
	SetExcludes(dir, nil)
	src := filepath.Join(dir, "a.c")
	writeFile(t, src, "int old_fn(void) { return 0; }\n")
	ctx := context.Background()
	if err := GtagsBuildIndex(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if hits, err := GtagsFindDefinitions(ctx, "old_fn", dir); err != nil || len(hits) != 1 {
		t.Skipf("gtags lookups do not work here: hits=%v err=%v", hits, err)
	}
	if hits, err := GtagsFindDefinitions(ctx, "added_fn", dir); err != nil || len(hits) != 0 {
		t.Fatalf("setup: hits=%v err=%v", hits, err)
	}
	writeFile(t, src, "int old_fn(void) { return 0; }\nint added_fn(void) { return 1; }\n")
	if err := GtagsBuildIndex(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if hits, err := GtagsFindDefinitions(ctx, "added_fn", dir); err != nil || len(hits) != 1 {
		t.Fatalf("cached absence survived GtagsBuildIndex: hits=%v err=%v", hits, err)
	}
}
