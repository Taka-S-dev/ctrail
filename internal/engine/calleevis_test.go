package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// visTree は files を一時ディレクトリに書き、opts の索引を作った Engine を返す。
// 索引の道具が無ければ飛ばす。
func visTree(t *testing.T, opts IndexOptions, files map[string]string) *Engine {
	t.Helper()
	if _, _, ok := findCtagsBin(); opts.Ctags && !ok {
		t.Skip("ctags is not installed")
	}
	if opts.Gtags && !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range e.Index(context.Background(), opts, nil).Steps {
		if !s.OK {
			t.Fatalf("%s index failed: %s", s.Index, s.Message)
		}
	}
	return e
}

// calleeNamed は callees の直下から name の呼び出し先を返す。
func calleeNamed(t *testing.T, e *Engine, file, fn, name string) Callee {
	t.Helper()
	r, err := e.Callees(context.Background(), CalleesOptions{Word: fn + "@" + file})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range r.Callees {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no callee %s in %s: %+v", name, fn, r.Callees)
	return Callee{}
}

var visIndexes = []struct {
	name string
	opts IndexOptions
}{
	{"ctags", IndexOptions{Ctags: true}},
	{"gtags", IndexOptions{Gtags: true}},
}

// 定義の候補が 1 つでも、取り込んでいないヘッダーの static なら、その呼び出しが届く先とは
// 言えない（ツリーの外の同名の関数かもしれない）。確かとせず、辿る先にもしない。
func TestCalleesHeaderStaticNotIncludedIsNotSure(t *testing.T) {
	for _, ix := range visIndexes {
		t.Run(ix.name, func(t *testing.T) {
			e := visTree(t, ix.opts, map[string]string{
				"h.h": "static int audit_helper(void)\n{\nreturn 1;\n}\n",
				"a.c": "int run(void)\n{\nreturn audit_helper();\n}\n",
			})
			c := calleeNamed(t, e, "a.c", "run", "audit_helper")
			if c.Confidence == "high" || c.Why == "" || c.Follow {
				t.Fatalf("unincluded header static reported as sure: confidence=%s follow=%v why=%q", c.Confidence, c.Follow, c.Why)
			}
		})
	}
}

// 取り込んでいるヘッダーの static は、候補が 1 つなら確か。
func TestCalleesHeaderStaticIncludedIsSure(t *testing.T) {
	for _, ix := range visIndexes {
		t.Run(ix.name, func(t *testing.T) {
			e := visTree(t, ix.opts, map[string]string{
				"h.h": "static int audit_helper(void)\n{\nreturn 1;\n}\n",
				"a.c": "#include \"h.h\"\nint run(void)\n{\nreturn audit_helper();\n}\n",
			})
			c := calleeNamed(t, e, "a.c", "run", "audit_helper")
			if c.Confidence != "high" || c.Why != "" || !c.Follow {
				t.Fatalf("included header static: confidence=%s follow=%v why=%q", c.Confidence, c.Follow, c.Why)
			}
		})
	}
}

// ほかの .c の static は、そのファイルの外からは呼べない。
func TestCalleesStaticInOtherSourceIsNotSure(t *testing.T) {
	for _, ix := range visIndexes {
		t.Run(ix.name, func(t *testing.T) {
			e := visTree(t, ix.opts, map[string]string{
				"b.c": "static int audit_helper(void)\n{\nreturn 1;\n}\n",
				"a.c": "int run(void)\n{\nreturn audit_helper();\n}\n",
			})
			c := calleeNamed(t, e, "a.c", "run", "audit_helper")
			if c.Confidence == "high" || c.Why == "" || c.Follow {
				t.Fatalf("static of another file reported as sure: confidence=%s follow=%v why=%q", c.Confidence, c.Follow, c.Why)
			}
		})
	}
}

// 見えない定義は context の「辿る価値のある呼び出し」に並べない。
func TestContextLeavesOutUnincludedHeaderStatic(t *testing.T) {
	e := visTree(t, IndexOptions{Ctags: true}, map[string]string{
		"h.h": "static int audit_helper(void)\n{\nreturn 1;\n}\n",
		"a.c": "int other(void);\nint run(void)\n{\nother();\nreturn audit_helper();\n}\nint other(void)\n{\nreturn 0;\n}\n",
	})
	r, err := e.Context(context.Background(), "run", "a.c", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range r.Callees {
		if c.Name == "audit_helper" {
			t.Fatalf("context presents the unincluded header static as a callee to follow: %+v", c)
		}
	}
}

// 呼び出しのあるファイルの static は、同じディレクトリのほかのファイルに同名の static が
// あっても、そちらに届く。
func TestCalleesOwnStaticBeatsSameDirStatic(t *testing.T) {
	for _, ix := range visIndexes {
		t.Run(ix.name, func(t *testing.T) {
			e := visTree(t, ix.opts, map[string]string{
				"b.c": "static int audit_helper(void)\n{\nreturn 1;\n}\n",
				"z.c": "static int audit_helper(void)\n{\nreturn 2;\n}\nint run(void)\n{\nreturn audit_helper();\n}\n",
			})
			c := calleeNamed(t, e, "z.c", "run", "audit_helper")
			if c.Def == nil || c.Def.File != "z.c" || c.Confidence != "high" || !c.Follow {
				t.Fatalf("own static not chosen as sure: def=%+v confidence=%s follow=%v why=%q", c.Def, c.Confidence, c.Follow, c.Why)
			}
		})
	}
}
