package engine

import (
	"context"
	"strings"
	"testing"
)

func TestParseUnifiedDiff(t *testing.T) {
	git := "diff --git a/net/rx.c b/net/rx.c\n--- a/net/rx.c\n+++ b/net/rx.c\n@@ -10,3 +10,4 @@ int rx_parse(int len)\n         return -1;\n-    rx_state = RX_BUSY;\n+    rx_state = RX_IDLE;\n+    log();\n     return len * 2;\n"
	svn := "Index: net/rx.h\n===================================================================\n--- net/rx.h\t(revision 12)\n+++ net/rx.h\t(working copy)\n@@ -1,2 +1,2 @@\n-#define RX_IDLE 0\n+#define RX_IDLE 9\n #define RX_BUSY 1\n"
	cs := parseUnifiedDiff(git + svn)
	if len(cs) != 2 || cs[0].path != "net/rx.c" || cs[1].path != "net/rx.h" {
		t.Fatalf("want net/rx.c and net/rx.h, got %+v", cs)
	}
	if len(cs[0].added) != 2 || cs[0].added[0] != 11 || cs[0].added[1] != 12 || len(cs[0].removed) != 1 || cs[0].removed[0] != 11 {
		t.Errorf("want lines 11 and 12 added and a removal at 11, got %+v", cs[0])
	}
	if len(cs[1].added) != 1 || cs[1].added[0] != 1 || cs[1].oldText[0] != "#define RX_IDLE 0" {
		t.Errorf("want the svn hunk read, got %+v", cs[1])
	}
}

func TestDiffImpactOnTree(t *testing.T) {
	e := indexedTree(t)
	diff := "--- a/net/rx.c\n+++ b/net/rx.c\n@@ -10,3 +10,3 @@\n         return -1;\n-    rx_state = RX_BUSY;\n+    rx_state = RX_IDLE;\n     return len * 2;\n" +
		"--- a/net/rx.h\n+++ b/net/rx.h\n@@ -1,2 +1,2 @@\n-#define RX_IDLE 0\n+#define RX_IDLE 2\n #define RX_BUSY 1\n"
	r, err := e.DiffImpact(context.Background(), DiffImpactOptions{Diff: diff})
	if err != nil {
		t.Fatal(err)
	}
	seeds := map[string]string{}
	for _, s := range r.Seeds {
		seeds[s.Name] = s.Kind
	}
	if seeds["rx_parse"] != "func" || seeds["RX_IDLE"] != "define" {
		t.Fatalf("want rx_parse (func) and RX_IDLE (define) as starting points, got %+v", r.Seeds)
	}
	var names []string
	for _, f := range r.Funcs {
		names = append(names, f.Func)
	}
	for _, want := range []string{"rx_read", "handle"} {
		if !contains(names, want) {
			t.Errorf("want %s reached, got %v", want, names)
		}
	}
	if len(r.Headers) != 1 || r.Headers[0].Sources < 2 {
		t.Errorf("want net/rx.h reaching its source files, got %+v", r.Headers)
	}
}

func TestParseUnifiedDiffForms(t *testing.T) {
	// svn の属性の差分は中身ではない。塊の行数を省いた見出し、中身が -- で始まる行
	svn := "Index: a.c\n===================================================================\n--- a.c\t(revision 3)\n+++ a.c\t(working copy)\n@@ -1,2 +1,2 @@\n int a;\n-int b;\n+int c;\n\nProperty changes on: a.c\n___________________________________________________________________\nAdded: svn:keywords\n## -0,0 +1 ##\n+Id\n"
	cs := parseUnifiedDiff(svn)
	if len(cs) != 1 || len(cs[0].added) != 1 || cs[0].added[0] != 2 {
		t.Errorf("svn property lines read as added lines: %+v", cs)
	}
	short := "--- a/b.c\n+++ b/b.c\n@@ -5 +5 @@\n--- x;\n+++ y;\n"
	cs = parseUnifiedDiff(short)
	if len(cs) != 1 || cs[0].path != "b.c" || len(cs[0].added) != 1 || cs[0].newText[5] != "++ y;" || cs[0].oldText[0] != "-- x;" {
		t.Errorf("hunk without counts or lines starting with -- misread: %+v", cs)
	}
}

func TestDiffImpactRemovedFunctionAndPrototype(t *testing.T) {
	e := indexedTree(t)
	// rx.c の頭に関数があったのを消した。消した塊の次の行は残った行で、その関数は変わっていない
	diff := "--- a/net/rx.c\n+++ b/net/rx.c\n@@ -1,4 +0,0 @@\n-int gone(void)\n-{\n-\treturn 1;\n-}\n" +
		"--- a/net/rx.h\n+++ b/net/rx.h\n@@ -2,0 +3,1 @@\n+int rx_parse(int len);\n"
	r, err := e.DiffImpact(context.Background(), DiffImpactOptions{Diff: diff})
	if err != nil {
		t.Fatal(err)
	}
	seeds := map[string]string{}
	for _, s := range r.Seeds {
		seeds[s.Name] = s.Kind
	}
	if seeds["gone"] != "removed" || seeds["rx_parse"] != "decl" {
		t.Errorf("want gone (removed) and rx_parse (decl), got %+v", r.Seeds)
	}
	for _, s := range r.Seeds {
		if s.Kind == "func" {
			t.Errorf("a removal before a function was charged to it: %+v", s)
		}
	}
}

// ファイルを消すだけの差分も変更として読む。旧いパスと消した行を残す
func TestParseUnifiedDiffDeletedAndRenamed(t *testing.T) {
	git := "diff --git a/a.c b/a.c\ndeleted file mode 100644\n--- a/a.c\n+++ /dev/null\n@@ -1 +0,0 @@\n-int target(void) { return 0; }\n"
	cs := parseUnifiedDiff(git)
	if len(cs) != 1 || !cs[0].deleted || cs[0].path != "a.c" || len(cs[0].oldText) != 1 {
		t.Fatalf("want a.c read as deleted with its removed line, got %+v", cs)
	}
	svn := "Index: b.c\n===================================================================\n--- b.c\t(revision 7)\n+++ b.c\t(nonexistent)\n@@ -1 +0,0 @@\n-int b;\n"
	if cs := parseUnifiedDiff(svn); len(cs) != 1 || !cs[0].deleted || cs[0].path != "b.c" {
		t.Errorf("want the svn deletion read, got %+v", cs)
	}
	quoted := "diff --git \"a/dir/sp ace.c\" \"b/dir/sp ace.c\"\n--- \"a/dir/sp ace.c\"\n+++ \"b/dir/sp ace.c\"\n@@ -1 +1 @@\n-int a;\n+int b;\n"
	if cs := parseUnifiedDiff(quoted); len(cs) != 1 || cs[0].path != "dir/sp ace.c" {
		t.Errorf("want the quoted git path unquoted, got %+v", cs)
	}
	pure := "diff --git a/old.h b/new.h\nsimilarity index 100%\nrename from old.h\nrename to new.h\n"
	if cs := parseUnifiedDiff(pure); len(cs) != 1 || !cs[0].renamed || cs[0].oldPath != "old.h" || cs[0].path != "new.h" {
		t.Errorf("want the pure rename kept, got %+v", cs)
	}
	edited := "diff --git a/old.c b/new.c\nsimilarity index 90%\nrename from old.c\nrename to new.c\n--- a/old.c\n+++ b/new.c\n@@ -1 +1 @@\n-int a;\n+int b;\n"
	if cs := parseUnifiedDiff(edited); len(cs) != 1 || !cs[0].renamed || cs[0].path != "new.c" || len(cs[0].added) != 1 {
		t.Errorf("want one change for a rename with edits, got %+v", cs)
	}
	plain := "--- orig/a.c\n+++ work/a.c\n@@ -1 +1 @@\n-int a;\n+int b;\n"
	if cs := parseUnifiedDiff(plain); len(cs) != 1 || cs[0].renamed || cs[0].deleted {
		t.Errorf("diff -u of two trees read as a rename or deletion: %+v", cs)
	}
}

// 消したファイルの関数・マクロ・型を起点にし、残ったツリーで名前を探す
func TestDiffImpactDeletedFile(t *testing.T) {
	e := indexedTree(t)
	diff := "diff --git a/net/legacy.c b/net/legacy.c\ndeleted file mode 100644\n--- a/net/legacy.c\n+++ /dev/null\n@@ -1,10 +0,0 @@\n" +
		"-#include \"rx.h\"\n-#define LEGACY_MAX 4\n-struct legacy_ctx {\n-    int n;\n-};\n-typedef struct legacy_ctx legacy_t;\n" +
		"-int rx_parse(int len)\n-{\n-    return len;\n-}\n"
	r, err := e.DiffImpact(context.Background(), DiffImpactOptions{Diff: diff})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Deleted) != 1 || r.Deleted[0] != "net/legacy.c" || len(r.Missing) != 0 {
		t.Errorf("want net/legacy.c reported as deleted, got deleted=%v missing=%v", r.Deleted, r.Missing)
	}
	seeds := map[string]string{}
	for _, s := range r.Seeds {
		seeds[s.Name] = s.Kind
	}
	for _, want := range []string{"LEGACY_MAX", "legacy_ctx", "legacy_t", "rx_parse"} {
		if seeds[want] != "removed" {
			t.Errorf("want %s as a removed starting point, got %+v", want, r.Seeds)
		}
	}
	var names []string
	for _, f := range r.Funcs {
		names = append(names, f.Func)
	}
	if !contains(names, "rx_read") {
		t.Errorf("want rx_read (calls rx_parse in the remaining tree) reached, got %v", names)
	}
	if !strings.Contains(r.Hint, "not in the tree") {
		t.Errorf("want the hint to say the deleted bodies are not in the tree, got %q", r.Hint)
	}
}

// 差分から始めても、impact NAME と同じ段の数え方で辿り、各行はすぐ下の段の名前を持つ。
func TestDiffImpactWalksLikeImpact(t *testing.T) {
	e := visTree(t, IndexOptions{Gtags: true, Ctags: true}, map[string]string{
		"chain.c": "int leaf(int x)\n{\n\treturn x + 1;\n}\n" +
			"int mid(int x) { return leaf(x); }\n" +
			"int upper(int x) { return mid(x); }\n" +
			"int top(int x) { return upper(x); }\n" +
			"int main(void) { return top(1); }\n",
	})
	ctx := context.Background()
	diff := "--- a/chain.c\n+++ b/chain.c\n@@ -1,4 +1,4 @@\n int leaf(int x)\n {\n-\treturn x;\n+\treturn x + 1;\n }\n"
	r, err := e.DiffImpact(ctx, DiffImpactOptions{Diff: diff})
	if err != nil {
		t.Fatal(err)
	}
	ir, err := e.Impact(ctx, ImpactOptions{Word: "leaf"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{}
	for _, lv := range ir.Levels {
		for _, f := range lv.Funcs {
			want[f.Func] = lv.Depth
		}
	}
	got := map[string]DiffFunc{}
	for _, f := range r.Funcs {
		got[f.Func] = f
	}
	if len(got) != len(want) {
		t.Errorf("diff reaches %v, impact reaches %v", got, want)
	}
	for name, d := range want {
		if got[name].Depth != d {
			t.Errorf("%s: diff depth %d, impact depth %d", name, got[name].Depth, d)
		}
	}
	if f := got["top"]; f.Depth != 3 || len(f.From) != 1 || f.From[0] != "upper" || len(f.Changes) != 1 || f.Changes[0] != "leaf" {
		t.Errorf("want top at depth 3 from upper (change leaf), got %+v", f)
	}
}
