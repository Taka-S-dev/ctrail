package search

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLruFileCacheByteBudget(t *testing.T) {
	c := &lruFileCache{budget: 100, items: map[string]*cacheEntry{}}
	mt := fileStamp{ok: true, size: 1, mtime: time.Now().UnixNano()}
	put := func(path string, size int) { c.put(path, mt, []string{path}, size) }

	put("a", 40)
	put("b", 40)
	if _, ok := c.get("a", mt); !ok {
		t.Fatal("a should be cached")
	}
	// a を触った直後に c を入れると予算超過で LRU 末尾の b が追い出される
	put("c", 40)
	if _, ok := c.get("b", mt); ok {
		t.Error("b should be evicted (budget exceeded)")
	}
	if _, ok := c.get("a", mt); !ok {
		t.Error("a should survive (recently used)")
	}
	if _, ok := c.get("c", mt); !ok {
		t.Error("c should be cached")
	}
	if c.total > c.budget {
		t.Errorf("total %d exceeds budget %d", c.total, c.budget)
	}

	// 同一パスの更新はサイズ差分だけ total に反映される
	put("a", 10)
	if want := 40 + 10; c.total != want {
		t.Errorf("total = %d, want %d (c=40 + a=10)", c.total, want)
	}

	// mtime 不一致はミス（古い内容を返さない）
	later := mt
	later.mtime += int64(time.Second)
	if _, ok := c.get("a", later); ok {
		t.Error("stale mtime must miss")
	}
}

// 時刻を保ったまま中身が変わった（大きさは違う）ファイルは読み直す。
func TestCachedLinesRereadsSizeChangeWithSameMtime(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.c")
	if err := os.WriteFile(file, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if lines, err := CachedLines(file); err != nil || lines[0] != "old" {
		t.Fatalf("setup: %v %v", lines, err)
	}
	if err := os.WriteFile(file, []byte("new and longer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	lines, err := CachedLines(file)
	if err != nil {
		t.Fatal(err)
	}
	if lines[0] != "new and longer" {
		t.Fatalf("size change with preserved mtime returned old content: %v", lines)
	}
}

// #else の枝は、入る条件（前の枝をすべて否定したもの）を持つ。
func TestElseTaken(t *testing.T) {
	src := []string{
		"#ifndef X", "a", "#else", "b", "#endif",
		"#ifdef Y", "#elif defined(Z) && W", "#else", "c", "#endif",
		"#if !defined(V)", "#else", "d", "#endif",
	}
	cases := map[int]string{4: "X", 9: "!Y && !(defined(Z) && W)", 13: "defined(V)"}
	for line, want := range cases {
		st := extractStack(src, line)
		if len(st) != 1 || st[0].Directive != "else" || st[0].Taken != want {
			t.Errorf("line %d: got %+v, want taken %q", line, st, want)
		}
	}
}
