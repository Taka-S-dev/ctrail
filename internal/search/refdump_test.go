package search

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// ダンプの行番号の欄（差と続く行の数）を、global -rx が返す行と同じにする。
// 例は postgres の ruleutils.c の palloc0（4131 4411 4467 5043 5044 5456 5457）。
func TestDecodeDumpLines(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []int
	}{
		{"@n 4131,280,56,576-1,412-1", []int{4131, 4411, 4467, 5043, 5044, 5456, 5457}},
		{"@n 79,17,6", []int{79, 96, 102}},
		{"@n 51-1", []int{51, 52}},
		{"@n 7", []int{7}},
		{"", nil},
		{"@n x", nil},
	} {
		if got := decodeDumpLines(tc.in, dumpMaxPerItem); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("decodeDumpLines(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// 細工した欄（とても長い続きの行、とても大きい差）でも、すぐに上限で止まる。
func TestDecodeDumpLinesBounded(t *testing.T) {
	t0 := time.Now()
	got := decodeDumpLines("@n 1-2147483647", dumpMaxPerItem)
	if len(got) > dumpMaxPerItem {
		t.Fatalf("decoded %d lines, want at most %d", len(got), dumpMaxPerItem)
	}
	if got := decodeDumpLines("@n 5,3-9999999999999", 10); len(got) != 10 {
		t.Fatalf("a huge run stops at the limit: %d lines", len(got))
	}
	if got := decodeDumpLines("@n 5,3-99999999999999999999", 10); !reflect.DeepEqual(got, []int{5}) {
		t.Fatalf("a run that does not parse stops decoding: %v", got)
	}
	if got := decodeDumpLines("@n 1,2147483647,1-100", dumpMaxPerItem); !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("line numbers past the cap are not decoded: %v", got)
	}
	if got := decodeDumpLines("@n 1-50", 5); len(got) != 5 {
		t.Fatalf("limit not kept: %v", got)
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Fatalf("decoding a crafted run took %v", d)
	}
}

// GPATH がリンク（ジャンクション）を通ってツリーの外に出るファイルを名指ししても、
// その参照は返さない（返すと、後でツリーの外のファイルを開く）。
func TestRefLinesOfDropsLinkOutOfTree(t *testing.T) {
	if _, err := exec.LookPath("gtags"); err != nil {
		t.Skip("gtags なし")
	}
	root := t.TempDir()
	outside := t.TempDir()
	write(t, filepath.Join(root, "a.c"), "int target_fn(void) { return 1; }\nint user(void) { return target_fn(); }\n")
	body := "int other(void) { return target_fn(); }\n"
	writeMkdir(t, filepath.Join(root, "sub", "o.c"), body)
	cmd := exec.Command("gtags")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("gtags の作成に失敗: %v %s", err, out)
	}
	before, err := RefLinesOf(context.Background(), root, map[string]bool{"target_fn": true})
	if err != nil {
		t.Fatal(err)
	}
	if !hasRefFile(before["target_fn"], "sub/o.c") {
		t.Fatalf("the fixture should index sub/o.c: %+v", before)
	}
	// 索引を作った後で、sub をツリーの外を指すリンクに差し替える（GPATH は ./sub/o.c のまま）
	if err := os.RemoveAll(filepath.Join(root, "sub")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(outside, "o.c"), body)
	if !dirLink(outside, filepath.Join(root, "sub")) {
		t.Skip("cannot create directory links here")
	}
	after, err := RefLinesOf(context.Background(), root, map[string]bool{"target_fn": true})
	if err != nil {
		t.Fatal(err)
	}
	if hasRefFile(after["target_fn"], "sub/o.c") {
		t.Fatalf("a GPATH entry through a link out of the tree was kept: %+v", after)
	}
	if !hasRefFile(after["target_fn"], "a.c") {
		t.Fatalf("the in-tree reference was lost: %+v", after)
	}
	for _, r := range after["target_fn"] {
		if abs, ok := TreeFilePath(root, r.File); !ok || abs != r.Abs {
			t.Errorf("Abs %q of %s is not the checked path %q", r.Abs, r.File, abs)
		}
	}
}

func hasRefFile(rs []RefLine, file string) bool {
	for _, r := range rs {
		if r.File == file {
			return true
		}
	}
	return false
}
