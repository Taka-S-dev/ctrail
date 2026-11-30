package search

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// 作り直しを途中で止めても、古い索引はそのまま残り、作業用の場所も残らない。
func TestGtagsBuildKeepsOldIndexWhenStopped(t *testing.T) {
	if !GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.c"), "int a(void){return 0;}\n")
	if err := GtagsBuildIndex(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, "GTAGS"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "b.c"), "int b(void){return 1;}\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := GtagsBuildIndex(ctx, dir); err == nil {
		t.Fatal("build with a cancelled context succeeded")
	}
	after, err := os.ReadFile(filepath.Join(dir, "GTAGS"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("old GTAGS changed or vanished (err=%v)", err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(StateDir(dir), "gtags-build-*"))
	if len(leftovers) > 0 {
		t.Fatalf("staging left behind: %v", leftovers)
	}
}

// 作り直しは読んだファイルごとに知らせる。
func TestGtagsBuildReportsFiles(t *testing.T) {
	if !GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	dir := t.TempDir()
	for _, n := range []string{"a.c", "b.c", "c.h"} {
		write(t, filepath.Join(dir, n), "int "+n[:1]+"(void);\n")
	}
	max := 0
	if err := GtagsBuildIndexProgress(context.Background(), dir, func(done, _ int) {
		if done > max {
			max = done
		}
	}); err != nil {
		t.Fatal(err)
	}
	if max != 3 {
		t.Fatalf("reported %d files, want 3", max)
	}
	if n, ok := CountGtagsSources(context.Background(), dir); !ok || n != 3 {
		t.Fatalf("CountGtagsSources = %d %v, want 3", n, ok)
	}
}

func TestGtagsProgressLine(t *testing.T) {
	for line, want := range map[string][2]string{
		" [12] extracting tags of src/a.c":   {"12", ""},
		" [3/40] extracting tags of src/a.c": {"3", "40"},
		"[Tue Dec 01 00:45:11 2026] Done.":   {"", ""},
	} {
		m := gtagsProgressLine.FindStringSubmatch(line)
		got := [2]string{}
		if m != nil {
			got = [2]string{m[1], m[2]}
		}
		if got != want {
			t.Errorf("%q: got %v, want %v", line, got, want)
		}
	}
}
