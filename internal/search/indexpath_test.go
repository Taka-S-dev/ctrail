package search

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// fileLink はファイルへのリンクを作る。Windows では権限が要ることがあり、作れなければ false。
func fileLink(target, link string) bool {
	return os.Symlink(target, link) == nil
}

// dirLink はフォルダへのリンクを作る。Windows で権限が無ければジャンクション（mklink /J、
// 権限なしで作れて、同じように外を指せる）で代える。どちらも作れなければ false。
func dirLink(target, link string) bool {
	if os.Symlink(target, link) == nil {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	return exec.Command("cmd", "/c", "mklink", "/J", link, target).Run() == nil
}

// ツリーの中のリンクがツリーの外を指すとき、索引がそのリンクを名指ししても開かず、
// 定義として返さない。ツリーの中を指すリンクは使える。
func TestIndexedFileSymlinkEscape(t *testing.T) {
	requireRg(t)
	root := t.TempDir()
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret.c"), "STACK_OF(X)\n*leak_fn(void)\n{\n}\n")
	writeMkdir(t, filepath.Join(outside, "dir", "o.c"), "STACK_OF(X)\n*dir_fn(void)\n{\n}\n")
	writeMkdir(t, filepath.Join(root, "real", "in.c"), "STACK_OF(X)\n*in_fn(void)\n{\n}\n")

	if !dirLink(filepath.Join(outside, "dir"), filepath.Join(root, "dir_link")) ||
		!dirLink(filepath.Join(root, "real"), filepath.Join(root, "real_link")) {
		t.Skip("cannot create directory links here")
	}
	// ファイルのリンクは Windows では権限が要る。作れたときだけ確かめる
	files := fileLink(filepath.Join(outside, "secret.c"), filepath.Join(root, "file_link.c")) &&
		fileLink(filepath.Join(root, "real", "in.c"), filepath.Join(root, "in_link.c"))

	line := func(file string) string {
		return "STACK_OF\t" + file + "\t/^STACK_OF(X)$/;\"\tf\tline:1\n"
	}
	tags := "STACK_OF\tsafestack.h\t/^# define STACK_OF(type) struct stack_st_##type$/;\"\td\tline:1\n" +
		line("dir_link/o.c") + line("real_link/in.c") + line("real/in.c")
	want := map[string]bool{
		"dir_link/o.c":   false,
		"real_link/in.c": true,
		"real/in.c":      true,
		"missing.c":      true, // 無いファイルは開けないので通してよい
	}
	wantIn := 2
	if files {
		tags += line("file_link.c") + line("in_link.c")
		want["file_link.c"], want["in_link.c"] = false, true
		wantIn = 3
	}
	write(t, filepath.Join(root, "tags"), tags)

	for rel, w := range want {
		if got := indexedFileInTree(root, filepath.Join(root, filepath.FromSlash(rel))); got != w {
			t.Errorf("indexedFileInTree(%s) = %v, want %v", rel, got, w)
		}
	}

	syms, err := ctagsParseSymbols(filepath.Join(root, "tags"))
	if err != nil {
		t.Fatal(err)
	}
	if len(syms.Misreads["leak_fn"]) != 0 || len(syms.Misreads["dir_fn"]) != 0 {
		t.Errorf("read a file outside the tree through a link: %+v", syms.Misreads)
	}
	if len(syms.Misreads["in_fn"]) != wantIn {
		t.Errorf("in-tree links must still work: %+v", syms.Misreads)
	}

	hits, err := CtagsFindDefinitions("STACK_OF", root)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, h := range hits {
		r, _ := filepath.Rel(root, h.File)
		got[filepath.ToSlash(r)] = true
	}
	for rel, w := range want {
		if rel == "missing.c" {
			continue
		}
		if got[rel] != w {
			t.Errorf("definition hit for %s = %v, want %v (hits %v)", rel, got[rel], w, got)
		}
	}
}

// 一度通ったフォルダが後からツリーの外へのリンクに差し替えられたら、次の判定では
// 通さない。無かったフォルダが後から作られたときも、その時点の中身で判定する。
func TestIndexedFileVerdictNotStale(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeMkdir(t, filepath.Join(root, "sub", "a.c"), "\n")
	writeMkdir(t, filepath.Join(outside, "a.c"), "\n")
	p := filepath.Join(root, "sub", "a.c")
	hits := []DefHit{{File: p}}
	if got := dropIndexedHitsOutside(root, hits); len(got) != 1 || !indexedFileInTree(root, p) {
		t.Fatal("in-tree file should pass")
	}
	if err := os.RemoveAll(filepath.Join(root, "sub")); err != nil {
		t.Fatal(err)
	}
	if !dirLink(outside, filepath.Join(root, "sub")) {
		t.Skip("cannot create directory links here")
	}
	if indexedFileInTree(root, p) {
		t.Error("a folder swapped for a link to the outside must not pass")
	}
	if got := dropIndexedHitsOutside(root, hits); len(got) != 0 {
		t.Errorf("hit through the swapped folder kept: %+v", got)
	}

	// 無かったフォルダ: 最初は無いので通るが、外へのリンクとして作られたら通さない
	q := filepath.Join(root, "later", "b.c")
	if !indexedFileInTree(root, q) {
		t.Fatal("a missing file cannot be opened, so it passes")
	}
	writeMkdir(t, filepath.Join(outside, "b.c"), "\n")
	if !dirLink(outside, filepath.Join(root, "later")) {
		t.Skip("cannot create directory links here")
	}
	if indexedFileInTree(root, q) {
		t.Error("a folder created later as a link to the outside must not pass")
	}
}

func TestTreeFilePath(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeMkdir(t, filepath.Join(root, "inc", "a.h"), "")
	if p, ok := TreeFilePath(root, "inc/a.h"); !ok || p != filepath.Join(root, "inc", "a.h") {
		t.Errorf("in-tree path refused: %q %v", p, ok)
	}
	for _, bad := range []string{"//host/share/x.h", `\host\share\x.h`, "../x.h", "inc/../../x.h", filepath.Join(outside, "x.h")} {
		if _, ok := TreeFilePath(root, bad); ok {
			t.Errorf("%q was accepted", bad)
		}
	}
	if dirLink(outside, filepath.Join(root, "out")) {
		if _, ok := TreeFilePath(root, "out/x.h"); ok {
			t.Error("a path out of the tree through a link was accepted")
		}
	}
}

// ルートをリンク越しの字面で渡し、ツリーの中のリンクもその字面で書かれているとき、
// ツリーの中として開く（macOS の一時フォルダ /var は /private/var のリンク）。
func TestIndexedFileRootThroughLink(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real_root")
	writeMkdir(t, filepath.Join(real, "src", "in.c"), "int in_fn(void);\n")
	root := filepath.Join(base, "root_alias")
	if !dirLink(real, root) || !dirLink(filepath.Join(root, "src"), filepath.Join(real, "src_link")) {
		t.Skip("cannot create directory links here")
	}
	for rel, want := range map[string]bool{
		"src/in.c":      true,
		"src_link/in.c": true,
	} {
		if got := indexedFileInTree(root, filepath.Join(root, filepath.FromSlash(rel))); got != want {
			t.Errorf("indexedFileInTree(%s) = %v, want %v", rel, got, want)
		}
	}
}
