package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestNameWordsAndKeyCalls(t *testing.T) {
	for name, want := range map[string]bool{
		"XLogInsert": true, "LWLockAcquire": true, "LockBuffer": true, "UnlockReleaseBuffer": true,
		"spin_lock_irqsave": true, "log_heap_new_cid": true, "jbd2_journal_stop": true,
		"BufferGetBlockNumber": false, "heap_prepare_insert": false, "blocksize": false,
	} {
		if got := keyCallName(name); got != want {
			t.Errorf("keyCallName(%s) = %v, want %v (words %v)", name, got, want, nameWords(name))
		}
	}
}

// 長い関数の後ろ半分（クリティカルセクションと WAL）を、頭だけ残して落とさない。
func TestBodyKeepCoversWholeFunction(t *testing.T) {
	var lines []string
	lines = append(lines, "int big(int x)", "{", "\tint a = 0;")
	for i := 0; i < 300; i++ {
		lines = append(lines, fmt.Sprintf("\ta += %d;", i))
	}
	lines = append(lines, "\tLockBuffer(buf, 1);", "\tSTART_CRIT_SECTION();", "\trecptr = XLogInsert(RM, 1);",
		"\tEND_CRIT_SECTION();", "\tif (a < 0)", "\t\tgoto fail;")
	for i := 0; i < 300; i++ {
		lines = append(lines, fmt.Sprintf("\ta -= %d;", i))
	}
	lines = append(lines, "\treturn a;", "fail:", "\telog(ERROR, \"bad\");", "\treturn -1;", "}")
	end := len(lines)
	keep := bodyKeep(lines, 1, end, 1, nil, nil)
	for _, want := range []string{"LockBuffer", "START_CRIT_SECTION", "XLogInsert", "END_CRIT_SECTION", "goto fail", "fail:", "elog", "return a", "return -1", "int big"} {
		found := false
		for n := 1; n <= end; n++ {
			if keep[n] && strings.Contains(lines[n-1], want) {
				found = true
			}
		}
		if !found {
			t.Errorf("line with %q left out", want)
		}
	}
	if len(keep) > contextKeepLines+contextKeepLines/4+20 {
		t.Errorf("kept %d lines of %d", len(keep), end)
	}
	if keep[150] {
		t.Error("a boring line in the middle was kept")
	}
}

// * は辿れる呼び出し先の全部ではなく、ログの組み立てとヘッダーの数行の取り出しを外す。
func TestCalleesWorthIsSelective(t *testing.T) {
	var big strings.Builder
	big.WriteString("int work(int x)\n{\n")
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&big, "\tx += %d;\n", i)
	}
	big.WriteString("\treturn x;\n}\n")
	e := visTree(t, IndexOptions{Gtags: true, Ctags: true}, map[string]string{
		"page.h": "static inline int PageGet(int p)\n{\n\treturn p + 1;\n}\n",
		"err.c":  "int errmsg(const char *f)\n{\n\treturn 0;\n}\n",
		"work.c": big.String(),
		"main.c": "#include \"page.h\"\nint work(int x);\nint errmsg(const char *f);\n" +
			"int top(int p)\n{\n\tint v = PageGet(p);\n\tif (v)\n\t\terrmsg(\"x\");\n\treturn work(v);\n}\n",
	})
	r, err := e.Callees(context.Background(), CalleesOptions{Word: "top"})
	if err != nil {
		t.Fatal(err)
	}
	worth := map[string]bool{}
	for _, c := range r.Callees {
		worth[c.Name] = c.Worth
		if !c.Follow {
			t.Errorf("%s: want still followable (Follow), got %+v", c.Name, c)
		}
	}
	if !worth["work"] || worth["PageGet"] || worth["errmsg"] {
		t.Errorf("want only work starred, got %v", worth)
	}
	cr, err := e.Context(context.Background(), "top", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cr.Callees) == 0 || cr.Callees[0].Name != "work" {
		t.Errorf("want work first in context, got %+v", cr.Callees)
	}
	for _, c := range cr.Callees {
		if c.Name == "errmsg" {
			t.Errorf("errmsg listed as worth following")
		}
	}
}
