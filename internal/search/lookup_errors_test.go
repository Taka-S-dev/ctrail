package search

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// 索引の検索も問い合わせの ctx に従う。キャンセルは「無い」ではなくキャンセルとして返り、
// 「無い」として覚えもしない
func TestGtagsLookupsReportCancel(t *testing.T) {
	if !GtagsInPath() {
		t.Skip("global not installed")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := GtagsFindDefinitions(ctx, "target", dir); !errors.Is(err, context.Canceled) {
		t.Errorf("GtagsFindDefinitions after cancel: err %v; want context.Canceled", err)
	}
	if _, ok := _gtagsDefCache.Load(gtagsCacheKey(dir, "target")); ok {
		t.Error("a canceled definition lookup was cached as an answer")
	}
	if _, err := gtagsRefsWithFlag(ctx, "target", dir, "-xr"); !errors.Is(err, context.Canceled) {
		t.Errorf("gtagsRefsWithFlag after cancel: err %v; want context.Canceled", err)
	}
	if _, ok := _gtagsRefsCache.Load(gtagsCacheKey(dir, "target") + "|-xr"); ok {
		t.Error("a canceled reference lookup was cached as an answer")
	}
}

// 並べ替えていない tags を rg で読む経路もキャンセルで止まる
func TestCtagsRipgrepLookupReportsCancel(t *testing.T) {
	requireRg(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "a.c"), "int target(void)\n{\n}\n")
	write(t, filepath.Join(root, "tags"), "target\ta.c\t/^int target(void)$/;\"\tf\tline:1\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := CtagsFindDefinitionsCtx(ctx, "target", root); !errors.Is(err, context.Canceled) {
		t.Fatalf("CtagsFindDefinitionsCtx after cancel: err %v; want context.Canceled", err)
	}
}

// 生成コードの長いパターン行があっても、その後ろのタグを読み続ける（並べ替え済み・未整列とも）
func TestCtagsFindDefinitionsReadsPastLongLines(t *testing.T) {
	requireRg(t)
	long := strings.Repeat("x", 300*1024)
	for _, sorted := range []bool{false, true} {
		root := t.TempDir()
		write(t, filepath.Join(root, "a.c"), "int target(void)\n{\n}\n")
		head := ""
		if sorted {
			head = "!_TAG_FILE_SORTED\t1\t/0=unsorted, 1=sorted, 2=foldcase/\n"
		}
		write(t, filepath.Join(root, "tags"), head+
			"target\ta.c\t/^int target(void) "+long+"$/;\"\tf\tline:1\n"+
			"target\ta.c\t/^int target(void)$/;\"\tf\tline:1\n")
		hits, err := CtagsFindDefinitions("target", root)
		if err != nil {
			t.Fatalf("sorted=%v: %v", sorted, err)
		}
		if len(hits) == 0 {
			t.Errorf("sorted=%v: the long tag line hid the definition", sorted)
		}
	}
}

// 未整列の tags でも同名のタグを全部返す。並べ替え済み（二分探索）と答えが変わらない
func TestCtagsRipgrepLookupKeepsEveryTag(t *testing.T) {
	requireRg(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "a.c"), "int target;\n")
	var b strings.Builder
	const n = 2001
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "target\ta.c\t/^int target;$/;\"\tv\tline:%d\n", i+1)
	}
	tagsPath := filepath.Join(root, "tags")
	write(t, tagsPath, b.String())
	hits, err := ctagsFindRipgrep(context.Background(), "target", tagsPath, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != n {
		t.Fatalf("unsorted tags lookup returned %d of %d tags", len(hits), n)
	}
}
