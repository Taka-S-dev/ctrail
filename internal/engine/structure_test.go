package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// structTree は深さの違う部分を持つ小さなツリー。net/tcp の2ファイルが core を使い、
// core は net と util.c を使う。
var structTree = map[string]string{
	"core/init.c": `int core_init(void) { return 0; }
int core_step(void) { return 1; }
int net_send(void);
int util_log(void);
int core_run(void) { return net_send() + util_log(); }
`,
	"core/other.c": `int core_init(void);
int core_other(void) { return core_init(); }
`,
	"net/tcp/send.c": `int core_init(void);
int core_step(void);
int util_log(void);
int net_send(void) { return core_init() + core_step() + util_log(); }
`,
	"net/tcp/recv.c": `int core_step(void);
int net_recv(void) { return core_step(); }
`,
	"util.c": `int util_log(void) { return 0; }
`,
}

// structEngine は structTree に gtags の索引だけを作る（地図は作らない）。gtags が無ければ飛ばす。
func structEngine(t *testing.T) *Engine {
	t.Helper()
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	root := t.TempDir()
	for name, body := range structTree {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := search.GtagsBuildIndex(context.Background(), root); err != nil {
		t.Fatalf("gtags: %v", err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func builtStructEngine(t *testing.T) *Engine {
	t.Helper()
	e := structEngine(t)
	if err := e.BuildStructure(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestStructureDepth(t *testing.T) {
	e := builtStructEngine(t)
	ctx := context.Background()
	r, err := e.StructureWith(ctx, StructureOptions{Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Built || r.Depth != 1 || !slices.Contains(r.Edges, "net>core:3") {
		t.Errorf("depth 1: built=%v depth=%d edges=%v, want net>core:3", r.Built, r.Depth, r.Edges)
	}
	r, err = e.StructureWith(ctx, StructureOptions{Depth: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Edges, "net/tcp>core/init.c:3") {
		t.Errorf("depth 2 edges = %v, want net/tcp>core/init.c:3", r.Edges)
	}
}

func TestStructureFocusFiles(t *testing.T) {
	e := builtStructEngine(t)
	ctx := context.Background()
	folded, err := e.StructureWith(ctx, StructureOptions{Focus: "net"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(folded.Outgoing, "net/tcp>core:3") {
		t.Errorf("folded outgoing = %v, want net/tcp>core:3", folded.Outgoing)
	}
	r, err := e.StructureWith(ctx, StructureOptions{Focus: "net", Files: true})
	if err != nil {
		t.Fatal(err)
	}
	if !r.FileLevel || !slices.Contains(r.Outgoing, "net/tcp/send.c>core:2") || !slices.Contains(r.Outgoing, "net/tcp/recv.c>core:1") {
		t.Errorf("file-level outgoing = %v (file_level=%v), want one row per file", r.Outgoing, r.FileLevel)
	}
}

func TestStructureEdge(t *testing.T) {
	e := builtStructEngine(t)
	ctx := context.Background()
	r, err := e.StructureWith(ctx, StructureOptions{Depth: 1, From: "net", To: "core"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Edge == nil || r.Edge.Total != 2 || r.Edge.Truncated != 0 || len(r.Edge.Symbols) != 2 {
		t.Fatalf("edge = %+v, want core_init and core_step", r.Edge)
	}
	step := r.Edge.Symbols[1]
	if step.Name != "core_step" || step.File != "core/init.c" || step.UsersTotal != 2 ||
		!slices.Equal(step.Users, []string{"net/tcp/recv.c", "net/tcp/send.c"}) {
		t.Errorf("core_step = %+v", step)
	}
	if !strings.Contains(r.Hint, "callers") {
		t.Errorf("hint = %q, want a pointer to def/callers", r.Hint)
	}

	// 切ったら切った数を残す
	r, err = e.StructureWith(ctx, StructureOptions{Depth: 1, From: "net", To: "core", Top: 1})
	if err != nil {
		t.Fatal(err)
	}
	if r.Edge.Total != 2 || r.Edge.Truncated != 1 || len(r.Edge.Symbols) != 1 {
		t.Errorf("top 1: edge = %+v, want 1 shown and truncated 1", r.Edge)
	}

	// focus の面（外から刺さる先は1段深い）とファイル単位の面でも引ける
	r, err = e.StructureWith(ctx, StructureOptions{Focus: "core", From: "net", To: "core/init.c"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Edge.Total != 2 {
		t.Errorf("focus core, net>core/init.c = %+v", r.Edge)
	}
	r, err = e.StructureWith(ctx, StructureOptions{Focus: "net", Files: true, From: "net/tcp/recv.c", To: "core"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Edge.Total != 1 || r.Edge.Symbols[0].Name != "core_step" {
		t.Errorf("focus net files, recv.c>core = %+v", r.Edge)
	}

	// 自動の全体図のラベルもそのまま渡せる
	ov, err := e.StructureWith(ctx, StructureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Edges) == 0 {
		t.Fatal("automatic overview has no edge")
	}
	label := ov.Edges[0][:strings.LastIndex(ov.Edges[0], ":")]
	from, to, _ := strings.Cut(label, ">")
	r, err = e.StructureWith(ctx, StructureOptions{From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if r.Edge.Total == 0 {
		t.Errorf("automatic overview edge %s gave no symbol", ov.Edges[0])
	}

	// 無いエッジは空で返し、聞き方を揃えるよう案内する（誤りにはしない）
	r, err = e.StructureWith(ctx, StructureOptions{From: "util.c", To: "net"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Edge == nil || r.Edge.Total != 0 || !strings.Contains(r.Hint, "same focus") {
		t.Errorf("missing edge: edge=%+v hint=%q", r.Edge, r.Hint)
	}
}

// 地図がまだ無ければ、新しい問い方でも今までどおり --build を案内する
func TestStructureNewOptionsBeforeBuild(t *testing.T) {
	e := structEngine(t)
	for _, o := range []StructureOptions{{Depth: 2}, {Focus: "net", Files: true}, {From: "net", To: "core"}} {
		r, err := e.StructureWith(context.Background(), o)
		if err != nil {
			t.Fatalf("%+v: %v", o, err)
		}
		if r.Built || r.Edge != nil || !strings.Contains(r.Hint, "structure --build") {
			t.Errorf("%+v: built=%v edge=%v hint=%q", o, r.Built, r.Edge, r.Hint)
		}
	}
}

func TestCheckStructureOptions(t *testing.T) {
	bad := map[string]StructureOptions{
		"between 0":         {Depth: -1},
		"between 0 (auto":   {Depth: 21},
		"one or the other":  {Depth: 2, Focus: "net"},
		"give the focus":    {Files: true},
		"needs both":        {From: "net"},
		"needs both (to)":   {To: "core"},
		"one or the other.": {Depth: 1, Focus: "net", From: "a", To: "b"},
	}
	for name, o := range bad {
		if err := CheckStructureOptions(o); err == nil {
			t.Errorf("%s: %+v was accepted", name, o)
		}
	}
	for _, o := range []StructureOptions{{}, {Depth: 20}, {Focus: "net", Files: true}, {Depth: 3, From: "a", To: "b"}, {Focus: "net", Files: true, From: "a", To: "b"}} {
		if err := CheckStructureOptions(o); err != nil {
			t.Errorf("%+v: %v", o, err)
		}
	}
	// 引数の誤りは地図や索引を見る前に返す
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.StructureWith(context.Background(), StructureOptions{Files: true}); err == nil {
		t.Error("StructureWith accepted files without a focus")
	}
}
