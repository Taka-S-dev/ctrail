package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// staleOneFile は a.c を索引してから中身を書き換え、索引の行が今のファイルと合わない木を作る。
func staleOneFile(t *testing.T, before, after string) *Engine {
	t.Helper()
	requireIndexers(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "a.c")
	if err := os.WriteFile(file, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := e.Index(context.Background(), IndexOptions{Gtags: true, Ctags: true}, nil)
	for _, s := range r.Steps {
		if !s.OK {
			t.Fatalf("index %s: %s", s.Index, s.Message)
		}
	}
	if err := os.WriteFile(file, []byte(after), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	return e
}

// 索引の行に別の関数が入っていたら、その関数を黙って読まずに、索引が古いと言って止まる
func TestBodyRefusesIndexLineHoldingAnotherFunction(t *testing.T) {
	e := staleOneFile(t, "int target(void)\n{\n return 1;\n}\n", "int other(void)\n{\n return 2;\n}\n")
	ctx := context.Background()
	d, err := e.Definition(ctx, "target", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Hits) != 1 || !d.Hits[0].Moved {
		t.Fatalf("setup: want the index hit marked moved, got %+v", d)
	}
	b, err := e.FuncBody(ctx, BodyOptions{Word: "target"})
	if err == nil {
		t.Fatalf("body target read another function: %q", b.Body)
	}
	if !strings.Contains(err.Error(), "index") {
		t.Errorf("want the error to say the index is out of date, got %v", err)
	}
	if c, err := e.Context(ctx, "target", "", 0); err == nil {
		t.Errorf("context target read another function: %s", c.Func)
	}
	if c, err := e.Callees(ctx, CalleesOptions{Word: "target"}); err == nil {
		t.Errorf("callees target read another function: %s", c.Caller)
	}
}

// 索引の行のテキストでは探し直せなくても、同じファイルに名前の合う関数が1つだけあれば、そこを読む
func TestBodyRelocatesMovedFunctionByName(t *testing.T) {
	e := staleOneFile(t,
		"int target(void)\n{\n return 1;\n}\n",
		"int other(void)\n{\n return 2;\n}\n\nstatic int target(int x)\n{\n return x;\n}\n")
	b, err := e.FuncBody(context.Background(), BodyOptions{Word: "target"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.Body, "target(int x)") || strings.Contains(b.Body, "other") {
		t.Fatalf("want the body of target found again by its name, got %q", b.Body)
	}
}
