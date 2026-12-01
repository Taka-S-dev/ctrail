package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// 索引づくりは進み具合のファイルを書き、終わったら結果と終わりの印を付ける。
func TestIndexWritesStateFile(t *testing.T) {
	requireIndexers(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte("int a(void){return 0;}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.Index(context.Background(), IndexOptions{Gtags: true, Ctags: true}, nil)
	s, ok := ReadIndexState(dir)
	if !ok {
		t.Fatal("no state file")
	}
	if !s.Done || s.Result == nil || len(s.Result.Steps) != 2 || s.PID != os.Getpid() {
		t.Fatalf("state = %+v", s)
	}
	if len(s.Progress) != 2 || !s.Progress[0].Final || !s.Progress[1].Final {
		t.Fatalf("progress = %+v", s.Progress)
	}
	if s.Stopped(s.Updated) {
		t.Fatal("a finished build reads as stopped")
	}
}

// 作業フォルダがツリーの外へのリンクなら、進み具合のファイルを書かない。
func TestIndexStateNotWrittenThroughLink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	link := filepath.Join(root, ".ctrail")
	if err := os.Symlink(outside, link); err != nil {
		// Windows でリンクを作る権限が無ければ、権限の要らないジャンクションで試す
		if runtime.GOOS != "windows" || exec.Command("cmd", "/c", "mklink", "/J", link, outside).Run() != nil {
			t.Skip("cannot create links here: ", err)
		}
	}
	newIndexStateWriter(root).finish(IndexResult{})
	if entries, _ := os.ReadDir(outside); len(entries) > 0 {
		t.Fatalf("wrote through the link: %v", entries)
	}
}
