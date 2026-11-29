package search

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// touchLater は p の時刻を進める（書き換えが同じ時刻の粒度に入らないように）。
func touchLater(t *testing.T, p string, d time.Duration) {
	t.Helper()
	at := time.Now().Add(d)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

// include の控えは、そのファイルを編集したら期限の前でも読み直す。
func TestGetFileIncludesSeesEditedFile(t *testing.T) {
	root := t.TempDir()
	SetExcludes(root, nil)
	writeFile(t, filepath.Join(root, "x.h"), "int x;\n")
	writeFile(t, filepath.Join(root, "y.h"), "int y;\n")
	src := filepath.Join(root, "a.c")
	writeFile(t, src, "#include \"x.h\"\n")
	nodes, err := GetFileIncludes(src, root)
	if err != nil || len(nodes) != 1 || nodes[0].ID != "x.h" {
		t.Fatalf("setup: %v %v", nodes, err)
	}
	writeFile(t, src, "#include \"y.h\"\n")
	touchLater(t, src, time.Minute)
	nodes, err = GetFileIncludes(src, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].ID != "y.h" {
		t.Fatalf("edited include list not reread: %v", nodes)
	}
}

// 逆 include の表は、索引を作り直したら（世代が変われば）期限の前でも作り直す。
func TestIncludersIndexRebuiltWithIndexGeneration(t *testing.T) {
	root := t.TempDir()
	SetExcludes(root, nil)
	writeFile(t, filepath.Join(root, "x.h"), "int x;\n")
	writeFile(t, filepath.Join(root, "a.c"), "#include \"x.h\"\n")
	ctx := context.Background()
	by, err := IncludersIndex(ctx, root)
	if err != nil || len(by["x.h"]) != 1 {
		t.Skipf("rg not usable here: %v %v", by, err)
	}
	writeFile(t, filepath.Join(root, "b.c"), "#include \"x.h\"\n")
	BumpIndexGen(root)
	by, err = IncludersIndex(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(by["x.h"]) != 2 {
		t.Fatalf("includers table kept across an index rebuild: %v", by["x.h"])
	}
}

// struct の本体から読んだメンバーは、ソースだけを編集したとき（tags はそのまま）にも
// 読み直す。前に引いて本体が空だった struct も同じ。
func TestStructBodyCacheSeesEditedSource(t *testing.T) {
	root := t.TempDir()
	SetExcludes(root, nil)
	hdr := filepath.Join(root, "s.h")
	writeFile(t, hdr, "struct audit_s {\n\tint first;\n};\n")
	writeFile(t, filepath.Join(root, "tags"), "!_TAG_FILE_FORMAT\t2\t/extended/\n"+
		"!_TAG_FILE_SORTED\t1\t/0=unsorted, 1=sorted, 2=foldcase/\n"+
		"audit_s\ts.h\t/^struct audit_s {$/;\"\ts\tline:1\n")
	defs := structDefsFromSource(root, "audit_s")
	if len(defs) != 1 || len(defs[0].members) != 1 || defs[0].members[0].Name != "first" {
		t.Fatalf("setup: %+v", defs)
	}
	writeFile(t, hdr, "struct audit_s {\n\tint first;\n\tint second;\n};\n")
	touchLater(t, hdr, time.Minute)
	defs = structDefsFromSource(root, "audit_s")
	if len(defs) != 1 || len(defs[0].members) != 2 {
		t.Fatalf("members cached across a source edit: %+v", defs)
	}
}
