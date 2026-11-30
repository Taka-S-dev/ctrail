package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// certTree は files を書いた、索引の無い Engine を返す（取り込みの判定は索引を使わない）。
func certTree(t *testing.T, files map[string]string) *Engine {
	t.Helper()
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
	return e
}

var hdrStatic = &linkage{defs: []funcDef{{File: "h.h", Line: 1, Static: true}}}

// #if 0 の中の #include は取り込みではない。それを根拠にヘッダーの static を確かとしない。
func TestHeaderStaticIncludedUnderIfZeroIsNotSure(t *testing.T) {
	for name, guard := range map[string]string{"if 0": "#if 0", "if (0)": "#if (0)", "if 1-1": "#if 1 - 1"} {
		t.Run(name, func(t *testing.T) {
			e := certTree(t, map[string]string{
				"h.h": "static int f(void) { return 1; }\n",
				"a.c": guard + "\n#include \"h.h\"\n#endif\nextern int f(void);\nint a(void) { return f(); }\n",
			})
			got, sure, why := e.reachesWhy(context.Background(), hdrStatic, "a.c")
			if sure {
				t.Fatalf("include under %s made the header static sure: got=%q why=%q", guard, got, why)
			}
			if vis, w := e.defVisible(context.Background(), "h.h", 1, "a.c"); vis != visNo {
				t.Fatalf("include under %s: defVisible=%v why=%q, want not visible", guard, vis, w)
			}
		})
	}
}

// 分からない条件（設定の無い #ifdef）の中の #include は、取り込むかもしれないが確かではない。
func TestHeaderStaticIncludedUnderUnknownConditionIsNotSure(t *testing.T) {
	e := certTree(t, map[string]string{
		"h.h": "static int f(void) { return 1; }\n",
		"a.c": "#ifdef USE_H\n#include \"h.h\"\n#endif\nint a(void) { return f(); }\n",
	})
	ctx := context.Background()
	got, sure, why := e.reachesWhy(ctx, hdrStatic, "a.c")
	if sure || got != "h.h" || !strings.Contains(why, "USE_H") {
		t.Fatalf("include under unknown #ifdef: got=%q sure=%v why=%q, want h.h, not sure, naming USE_H", got, sure, why)
	}
	if vis, w := e.defVisible(ctx, "h.h", 1, "a.c"); vis != visMaybe || !strings.Contains(w, "USE_H") {
		t.Fatalf("defVisible=%v why=%q, want maybe naming USE_H", vis, w)
	}

	// 設定で真と決まれば確か、偽と決まれば取り込まない
	on, err := e.WithProfile(ctx, ProfileSpec{Defines: []string{"USE_H"}, NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, sure, why := e.reachesWhy(on, hdrStatic, "a.c"); !sure || got != "h.h" {
		t.Fatalf("with -DUSE_H: got=%q sure=%v why=%q, want h.h sure", got, sure, why)
	}
	off, err := e.WithProfile(ctx, ProfileSpec{Undefs: []string{"USE_H"}, NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	if vis, w := e.defVisible(off, "h.h", 1, "a.c"); vis != visNo {
		t.Fatalf("with -UUSE_H: defVisible=%v why=%q, want not visible", vis, w)
	}
}

// 同じ名前のヘッダーから近さで選んだ取り込みは、確かな根拠にしない。
func TestHeaderStaticThroughGuessedIncludeIsNotSure(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	e := certTree(t, map[string]string{
		"x/cfg.h": "static int f(void) { return 1; }\n",
		"y/cfg.h": "int g(void);\n",
		"x/a.c":   "#include <cfg.h>\nint a(void) { return f(); }\n",
	})
	l := &linkage{defs: []funcDef{{File: "x/cfg.h", Line: 1, Static: true}}}
	got, sure, why := e.reachesWhy(context.Background(), l, "x/a.c")
	if sure || got != "x/cfg.h" || !strings.Contains(why, "guess") {
		t.Fatalf("guessed include: got=%q sure=%v why=%q, want x/cfg.h, not sure, saying it was a guess", got, sure, why)
	}
}

// 取り込みを辿りきれなかったときは、見えたヘッダーの static が 1 つでも確かとしない
// （辿れなかった先に、同じ名前のものがあるかもしれない）。
func TestHeaderStaticWithIncompleteClosureIsNotSure(t *testing.T) {
	old := includeClosureMax
	includeClosureMax = 1
	t.Cleanup(func() { includeClosureMax = old })
	e := certTree(t, map[string]string{
		"h.h": "static int f(void) { return 1; }\n",
		"x.h": "#include \"y.h\"\n",
		"y.h": "int y;\n",
		"a.c": "#include \"h.h\"\n#include \"x.h\"\nint a(void) { return f(); }\n",
	})
	got, sure, why := e.reachesWhy(context.Background(), hdrStatic, "a.c")
	if sure || got != "h.h" || !strings.Contains(why, "could not all be followed") {
		t.Fatalf("incomplete closure: got=%q sure=%v why=%q, want h.h, not sure, saying the includes were not all followed", got, sure, why)
	}
}

// 確かな取り込みは今までどおり確か（#if の外、インクルードガードの中、真と決まる #if の中）。
func TestHeaderStaticIncludedPlainlyStaysSure(t *testing.T) {
	e := certTree(t, map[string]string{
		"h.h":   "#ifndef H_H\n#define H_H\nstatic int f(void) { return 1; }\n#endif\n",
		"mid.h": "#ifndef MID_H\n#define MID_H\n#if 1\n#include \"h.h\"\n#endif\n#endif\n",
		"a.c":   "#include \"mid.h\"\nint a(void) { return f(); }\n",
	})
	l := &linkage{defs: []funcDef{{File: "h.h", Line: 3, Static: true}}}
	if got, sure, why := e.reachesWhy(context.Background(), l, "a.c"); !sure || got != "h.h" {
		t.Fatalf("plain include: got=%q sure=%v why=%q, want h.h sure", got, sure, why)
	}
}

// callees でも、#if 0 の中でしか取り込まないヘッダーの static は確かな呼び出し先にしない。
func TestCalleesHeaderStaticUnderIfZeroIsNotSure(t *testing.T) {
	for _, ix := range visIndexes {
		t.Run(ix.name, func(t *testing.T) {
			e := visTree(t, ix.opts, map[string]string{
				"h.h": "static int audit_helper(void)\n{\nreturn 1;\n}\n",
				"a.c": "#if 0\n#include \"h.h\"\n#endif\nint run(void)\n{\nreturn audit_helper();\n}\n",
			})
			c := calleeNamed(t, e, "a.c", "run", "audit_helper")
			if c.Confidence == "high" || c.Why == "" || c.Follow {
				t.Fatalf("header static included only under #if 0: confidence=%s follow=%v why=%q", c.Confidence, c.Follow, c.Why)
			}
		})
	}
}

// 同じヘッダーを #if 0 の中と外の両方で取り込むなら、外のほうで確か。
func TestHeaderStaticIncludedAlsoOutsideIfZeroIsSure(t *testing.T) {
	e := certTree(t, map[string]string{
		"h.h": "static int f(void) { return 1; }\n",
		"a.c": "#if 0\n#include \"h.h\"\n#endif\n#include \"h.h\"\nint a(void) { return f(); }\n",
	})
	if got, sure, why := e.reachesWhy(context.Background(), hdrStatic, "a.c"); !sure || got != "h.h" {
		t.Fatalf("include outside #if 0 too: got=%q sure=%v why=%q, want h.h sure", got, sure, why)
	}
}

// 起動したままの Engine で、ソースから #include を消したら、前に作った取り込みの集合で
// 確かと言い続けない（呼ぶ側のファイルでも、間のヘッダーでも）。
func TestHeaderStaticAfterIncludeRemovedIsNotSure(t *testing.T) {
	for _, edited := range []string{"a.c", "mid.h"} {
		t.Run(edited, func(t *testing.T) {
			e := certTree(t, map[string]string{
				"h.h":   "static int f(void) { return 1; }\n",
				"mid.h": "#include \"h.h\"\n",
				"a.c":   "#include \"mid.h\"\nint a(void) { return f(); }\n",
			})
			ctx := context.Background()
			if _, sure, why := e.reachesWhy(ctx, hdrStatic, "a.c"); !sure {
				t.Fatalf("setup: h.h should be included: why=%q", why)
			}
			body := map[string]string{
				"a.c":   "extern int f(void);\nint a(void) { return f(); }\n",
				"mid.h": "/* no longer includes h.h */\n",
			}[edited]
			if err := os.WriteFile(filepath.Join(e.Root, edited), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if got, sure, why := e.reachesWhy(ctx, hdrStatic, "a.c"); sure {
				t.Fatalf("include removed from %s but still sure: got=%q why=%q", edited, got, why)
			}
			if vis, w := e.defVisible(ctx, "h.h", 1, "a.c"); vis != visNo {
				t.Fatalf("include removed from %s: defVisible=%v why=%q, want not visible", edited, vis, w)
			}
		})
	}
}

// 同じ Engine で問い合わせを続けるとき（起動したままの MCP）、#include を消した後の callees は
// 前の問い合わせで作った閉包を使わない。
func TestCalleesAfterIncludeRemovedIsNotSure(t *testing.T) {
	e := visTree(t, IndexOptions{Ctags: true}, map[string]string{
		"h.h": "static int audit_helper(void)\n{\nreturn 1;\n}\n",
		"a.c": "#include \"h.h\"\nint run(void)\n{\nreturn audit_helper();\n}\n",
	})
	if c := calleeNamed(t, e, "a.c", "run", "audit_helper"); c.Confidence != "high" {
		t.Fatalf("setup: included header static should be high: %+v", c)
	}
	if err := os.WriteFile(filepath.Join(e.Root, "a.c"), []byte("/* no include */\nint run(void)\n{\nreturn audit_helper();\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := calleeNamed(t, e, "a.c", "run", "audit_helper"); c.Confidence == "high" || c.Follow {
		t.Fatalf("include removed but callee still sure: confidence=%s follow=%v why=%q", c.Confidence, c.Follow, c.Why)
	}
}
