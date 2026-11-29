package render

import (
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

func TestDotQuote(t *testing.T) {
	cases := map[string]string{
		`plain`:            `"plain"`,
		`a "b" c`:          `"a \"b\" c"`,
		`C:\path\x.c`:      `"C:\\path\\x.c"`,
		"two\nlines":       `"two\nlines"`,
		`s->method->read`:  `"s->method->read"`,
		`trailing\`:        `"trailing\\"`,
		"cr\r\nlf":         `"cr\nlf"`,
		`#if defined(X)`:   `"#if defined(X)"`,
		`label="injected"`: `"label=\"injected\""`,
	}
	for in, want := range cases {
		if got := DotQuote(in); got != want {
			t.Errorf("DotQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestMermaidText(t *testing.T) {
	cases := map[string]string{
		`plain`:             `plain`,
		`say "hi"`:          `say #quot;hi#quot;`,
		`a|b`:               `a#124;b`,
		`#if A && B`:        `#35;if A #amp;#amp; B`,
		`s->read`:           `s-#gt;read`,
		`x<y>`:              `x#lt;y#gt;`,
		"line\nbreak\ttab":  `line break tab`,
		"`code`":            `#96;code#96;`,
		`#quot; stays text`: `#35;quot; stays text`,
	}
	for in, want := range cases {
		if got := MermaidText(in); got != want {
			t.Errorf("MermaidText(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestMermaidID(t *testing.T) {
	cases := map[string]string{
		"helper":            "n_helper",
		"helper@fs/a.c":     "n_helper_fs_a_c",
		"end":               "n_end",
		"3d":                "n_3d",
		"s->m->read":        "n_s__m__read",
		"src/include/x.h":   "n_src_include_x_h",
		"日本語":               "n_" + strings.Repeat("_", len("日本語")),
		"(registration)":    "n__registration_",
		"a b\"c":            "n_a_b_c",
		"name_with_unders_": "n_name_with_unders_",
	}
	for in, want := range cases {
		if got := MermaidID(in); got != want {
			t.Errorf("MermaidID(%q) = %s, want %s", in, got, want)
		}
	}
}

// 同じ名前の static が 2 つのファイルにあれば、節点は name@file で分かれ、
// ファイルの無い根は、同じ名前でファイルの分かる節点が 1 つならそれにまとまる。
func TestCallersGraphIDs(t *testing.T) {
	r := engine.CallersResult{Word: "target", Callers: []engine.CallerNode{
		{Func: "helper", File: "a.c", CallLine: 3, Callers: []engine.CallerNode{
			{Func: "entry", File: "main.c", CallLine: 9},
		}},
		{Func: "helper", File: "b.c", CallLine: 4, Through: ".read", Indirect: true},
		{Func: "wrap", File: "c.c", CallLine: 5, ViaMacro: "CALL_IT", When: []string{"x > 0"},
			Cond: &engine.Cond{If: []string{"defined(CONFIG_FOO)"}}},
		{Func: "target", File: "t.c", CallLine: 7},
	}}
	dot := CallersGraph(r, "dot")
	for _, want := range []string{
		`digraph "callers of target" {`,
		`"helper@a.c" -> "target"`,
		`"helper@b.c" -> "target" [label="via .read", style=dashed]`,
		`"entry" -> "helper@a.c"`,
		`"wrap" -> "target" [label="macro CALL_IT; when x > 0; #if defined(CONFIG_FOO)"]`,
		`"target" -> "target"`,
		`"target" [label="target\nt.c", style=bold, penwidth=2]`,
	} {
		if !strings.Contains(dot, want) {
			t.Errorf("dot: missing %s in\n%s", want, dot)
		}
	}
	mm := CallersGraph(r, "mermaid")
	for _, want := range []string{
		"flowchart LR",
		`n_helper_a_c["helper<br/>a.c"]`,
		`n_helper_b_c -.->|"via .read"| n_target`,
		`n_wrap -->|"macro CALL_IT; when x #gt; 0; #35;if defined(CONFIG_FOO)"| n_target`,
		"style n_target stroke-width:3px",
	} {
		if !strings.Contains(mm, want) {
			t.Errorf("mermaid: missing %s in\n%s", want, mm)
		}
	}
}

// path F F（再帰）は F に戻る輪になる。終わりの F はファイルが無くても始まりの F と同じ節点。
func TestPathGraphLoop(t *testing.T) {
	r := engine.PathResult{From: "even", To: "even", Found: true, Hops: 2, Path: []engine.Step{
		{Func: "even", File: "rec.c", CallLine: 21},
		{Func: "odd", File: "rec.c", CallLine: 26},
		{Func: "even"},
	}}
	dot := PathGraph(r, "dot")
	if !strings.Contains(dot, `"even" -> "odd"`) || !strings.Contains(dot, `"odd" -> "even"`) || strings.Count(dot, `[label="even`) != 1 {
		t.Errorf("path loop:\n%s", dot)
	}
}

// 状態の遷移は関数の名前付きの辺。遷移元の分からない代入は (unknown) から出る。
func TestStatesGraph(t *testing.T) {
	var r engine.StatesResult
	r.Summary.Var = "state"
	r.Summary.States = []string{"S_INIT", "S_RUN"}
	r.Summary.Funcs = []string{"a.c:start", "a.c:reset"}
	r.Summary.From = append(r.Summary.From,
		search.StateFrom{From: "S_INIT", Edges: []search.StateEdge{{To: "S_RUN", Fn: 0, Via: "go_run"}}},
		search.StateFrom{From: "", Edges: []search.StateEdge{{To: "S_INIT", Fn: 1}}})
	dot := StatesGraph(r, "dot")
	for _, want := range []string{`"S_INIT" -> "S_RUN" [label="start; via go_run"]`, `"(unknown)" -> "S_INIT" [label="reset"]`, `"S_RUN" [label="S_RUN", shape=ellipse]`} {
		if !strings.Contains(dot, want) {
			t.Errorf("missing %s in\n%s", want, dot)
		}
	}
	mm := StatesGraph(r, "mermaid")
	if !strings.Contains(mm, `title: "states of state"`) || !strings.Contains(mm, `n_S_INIT -->|"start; via go_run"| n_S_RUN`) {
		t.Errorf("mermaid:\n%s", mm)
	}
}

// 影響の辺は使う側から使われる側へ。表は破線で、メンバーを添える。
func TestImpactGraph(t *testing.T) {
	r := engine.ImpactResult{Word: "helper", Levels: []engine.ImpactLevel{
		{Depth: 1, Funcs: []engine.ImpactFunc{{Func: "a_read", File: "a.c", Via: "helper"}, {Func: "a_ops", File: "a.c", Via: "helper", Table: true, Slot: &engine.Slot{Struct: "ops", Member: "read"}}}},
		{Depth: 2, Funcs: []engine.ImpactFunc{{Func: "entry", File: "a.c", Via: "a_read"}}},
	}}
	dot := ImpactGraph(r, "dot")
	for _, want := range []string{`"a_read" -> "helper";`, `"a_ops" -> "helper" [label="table .read", style=dashed]`, `"entry" -> "a_read";`} {
		if !strings.Contains(dot, want) {
			t.Errorf("missing %s in\n%s", want, dot)
		}
	}
}

// 記号を _ にして同じになる id には番号を付ける（別の節点が 1 つにならない）。
func TestMermaidIDCollision(t *testing.T) {
	r := engine.IncludesResult{File: "a.h", Links: []engine.IncludeLink{{From: "a.h", To: "x-y.h"}, {From: "a.h", To: "x_y.h"}}}
	mm := IncludesGraph(r, "mermaid")
	if !strings.Contains(mm, "n_x_y_h[[") || !strings.Contains(mm, "n_x_y_h_2[[") {
		t.Errorf("collision:\n%s", mm)
	}
}

// 関数ポインタを通す呼び出しは破線の節点になり、引いた行き先へ破線でつながる。
func TestCalleesGraphIndirect(t *testing.T) {
	r := engine.CalleesResult{Caller: "run", File: "a.c", Callees: []engine.Callee{{Name: "helper", Def: &engine.Loc{File: "a.c", Line: 3}}},
		Indirect: []engine.IndirectCall{
			{Name: "read", Receiver: "o", Resolved: true, Targets: []string{"a_read", "b_read"}, Total: 5},
			{Name: "hook", Pointer: true, Resolved: true, Targets: []string{"on_hook"}, Total: 1},
		}}
	dot := CalleesGraph(r, "dot")
	for _, want := range []string{
		`"run" -> "helper";`,
		`"run" -> "o->read" [label="via .read", style=dashed]`,
		`"o->read" -> "a_read" [style=dashed]`,
		`"o->read" -> "+3 more" [style=dashed]`,
		`"run" -> "hook" [label="via hook", style=dashed]`,
		`"hook" -> "on_hook" [style=dashed]`,
	} {
		if !strings.Contains(dot, want) {
			t.Errorf("missing %s in\n%s", want, dot)
		}
	}
}

// 循環はまとまり（DOT の cluster、Mermaid の subgraph）ごとに描く。
func TestCyclesGraph(t *testing.T) {
	r := engine.CyclesResult{Scope: ".", Cycles: []engine.Cycle{{Size: 2,
		Nodes: []engine.CycleNode{{Name: "even", File: "rec.c"}, {Name: "odd", File: "rec.c"}},
		Edges: []engine.CycleEdge{{From: "even", To: "odd"}, {From: "odd", To: "even"}}}}}
	dot := CyclesGraph(r, "dot")
	if !strings.Contains(dot, `subgraph "cluster_1" {`) || !strings.Contains(dot, `"odd" -> "even";`) {
		t.Errorf("dot:\n%s", dot)
	}
	mm := CyclesGraph(r, "mermaid")
	if !strings.Contains(mm, `subgraph g1["cycle 1 (2)"]`) || !strings.Contains(mm, "n_even --> n_odd") {
		t.Errorf("mermaid:\n%s", mm)
	}
}
