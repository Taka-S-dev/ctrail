package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 答えに出たファイルのうち、索引の後に変わったものだけを名前で言う
func TestAnswerWarningNamesChangedFiles(t *testing.T) {
	root := t.TempDir()
	write := func(rel string, at time.Time) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("int x;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	built := now.Add(-time.Hour)
	write("net/old.c", now.Add(-2*time.Hour))
	write("GTAGS", built)
	write("tags", built)
	write("net/rx.c", now)
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	ans := CallersResult{Callers: []CallerNode{{Func: "a", File: "net/rx.c"}, {Func: "b", File: "net/old.c"}, {Func: "c", File: "net/rx.c"}}}
	af, ok := e.CheckAnswerFiles(ans)
	if !ok || af.Files != 2 || strings.Join(af.Changed, ",") != "net/rx.c" {
		t.Fatalf("CheckAnswerFiles = %+v, %v", af, ok)
	}
	w := answerWarningText("", af)
	if !strings.Contains(w, "1 of the 2 file(s)") || !strings.Contains(w, "net/rx.c") || strings.Contains(w, "old.c") {
		t.Errorf("warning: %s", w)
	}
	// 答えのファイルが変わっていなければ、ツリーの注意にそう添える
	af2, _ := e.CheckAnswerFiles(DefResult{Hits: []Def{{File: "net/old.c"}}})
	if w := answerWarningText("warning: stale", af2); !strings.Contains(w, "have not changed") {
		t.Errorf("unchanged files: %s", w)
	}
	// ファイルの無い答えは、今までの注意のまま
	if _, ok := e.CheckAnswerFiles(MacroValue{}); ok {
		t.Error("an answer without files should not be judged")
	}
	// status は変わったソースを数える
	if c := e.changedSources(); c == nil || c.Count != 1 || c.Newest[0] != "net/rx.c" {
		t.Errorf("changedSources = %+v", c)
	}
}
