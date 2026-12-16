package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 小さなツリーに索引を作り、メモリの上でクライアントとつないで、全部のツールを1回ずつ
// 呼ぶ。ツールの入力の形（JSON の名前）と、答えの文章の要所を固定する。

var testTree = map[string]string{
	"ops.h": `struct ops {
    int (*read)(int fd);
};
#define STACK_OF(t) struct stack_st_##t
#define LIMIT 4
struct item;
typedef enum {
    ST_IDLE,
    ST_BUSY = LIMIT, /* waiting */
} state_t;
`,
	"a.c": `#include "ops.h"

static int helper(int x)
{
    return x + LIMIT;
}

static int a_read(int fd)
{
    return helper(fd);
}

struct ops a_ops = {
    .read = a_read,
};

STACK_OF(item) *items(void)
{
    return 0;
}

int run(struct ops *o, int state)
{
    switch (state) {
    case 1:
        state = 2;
        break;
    }
    return o->read(state);
}

int entry(void)
{
    return run(&a_ops, 1) + (items() != 0);
}
`,
	"hook.c": `void (*on_done)(int code);

void finish(int code)
{
    if (on_done)
        on_done(code);
}
`,
	"log.c": `void report(const char *path, int fd)
{
    if (fd < 0)
        log_error("could not open file "
                  "\"%s\": %m", path);
}
`,
}

func connect(t *testing.T) (*mcp.ClientSession, string) {
	t.Helper()
	return connectTree(t, testTree)
}

// connectTree は tree（ルート相対の名前 → 中身、サブディレクトリ可）でつなぐ。
func connectTree(t *testing.T, tree map[string]string) (*mcp.ClientSession, string) {
	t.Helper()
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	root := t.TempDir()
	for name, body := range tree {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := engine.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if e.Status().Ctags.Bin == "" {
		t.Skip("ctags is not installed")
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "ctrail-test"}, &mcp.ServerOptions{Instructions: instructions})
	register(s, e)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "client"}, nil)
	cs, err := c.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, root
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	if r.IsError {
		t.Fatalf("%s returned an error: %s", name, b.String())
	}
	return b.String()
}

func TestTools(t *testing.T) {
	cs, _ := connect(t)
	ctx := context.Background()

	lt, err := cs.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	loaded := map[string]bool{}
	names := map[string]bool{}
	for _, tool := range lt.Tools {
		names[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("%s has no description", tool.Name)
		}
		if v, _ := tool.Meta["anthropic/alwaysLoad"].(bool); v {
			loaded[tool.Name] = true
		}
	}
	for _, n := range []string{"status", "context", "def", "search", "callers", "callees", "body"} {
		if !loaded[n] {
			t.Errorf("%s should ask to be loaded up front", n)
		}
	}
	if len(loaded) != 7 {
		t.Errorf("%d tools ask to be loaded up front, want 7: %v", len(loaded), loaded)
	}

	if out := call(t, cs, "index", nil); !strings.Contains(out, "gtags") {
		t.Fatalf("index: %s", out)
	}

	cases := []struct {
		tool string
		args map[string]any
		want []string
	}{
		{"status", nil, []string{"gtags"}},
		{"status", map[string]any{"coverage": true}, []string{"coverage:"}},
		{"def", map[string]any{"words": []string{"helper", "STACK_OF", "items"}}, []string{"a.c:3", "ops.h:4", "a.c:17"}},
		{"sym", map[string]any{"pattern": "^a_"}, []string{"a_read", "a_ops"}},
		{"search", map[string]any{"pattern": "o->read"}, []string{"a.c:29"}},
		{"search", map[string]any{"pattern": "helper", "group": "func"}, []string{"function(s)", "a_read"}},
		{"search", map[string]any{"pattern": "helper", "files": true}, []string{"a.c"}},
		{"refs", map[string]any{"word": "state", "assign": true}, []string{"a.c:26"}},
		{"callers", map[string]any{"word": "helper"}, []string{"a_read"}},
		{"callers", map[string]any{"word": "run", "arg": 2}, []string{"1"}},
		{"callees", map[string]any{"word": "entry"}, []string{"run", "items"}},
		{"path", map[string]any{"from": "entry", "to": "helper"}, []string{"run", "a_read", "helper"}},
		{"impact", map[string]any{"word": "helper"}, []string{"a_read"}},
		{"impact_diff", map[string]any{"diff": "--- a/a.c\n+++ b/a.c\n@@ -5,1 +5,1 @@\n-    return x;\n+    return x + LIMIT;\n"}, []string{"helper"}},
		{"body", map[string]any{"word": "helper"}, []string{"return x + LIMIT"}},
		{"symbols", map[string]any{"file": "a.c"}, []string{"entry"}},
		{"read", map[string]any{"file": "a.c", "start": 1, "end": 2}, []string{"#include"}},
		{"ifdef", map[string]any{"file": "a.c", "line": 5}, nil},
		{"states", map[string]any{"var": "state"}, []string{"2"}},
		{"context", map[string]any{"word": "a_read"}, []string{"helper"}},
		{"context", map[string]any{"words": []string{"entry", "helper"}}, []string{"how the functions connect", "path entry -> helper", "== helper"}},
		{"unused", map[string]any{}, nil},
		{"logsite", map[string]any{"text": `could not open file "base/1/1259": No such file or directory`}, []string{"log.c:4", "[report@1]", "log_error", "whole format", "[when if fd < 0]"}},
		{"message", map[string]any{"name": "ST_BUSY"}, []string{"ST_BUSY = 4", "defined at ops.h:9"}},
		{"stack", map[string]any{"text": "helper a_read run"}, []string{"<- #1 a_read: direct call", "<- #2 run: through pointer ->read"}},
		{"members", map[string]any{"type": "ops"}, []string{"read"}},
		{"typeof", map[string]any{"file": "a.c", "line": 29, "expr": "o"}, []string{"ops"}},
		{"targets", map[string]any{"member": "read", "type": "ops"}, []string{"a_read"}},
		{"includes", map[string]any{"file": "a.c"}, []string{"ops.h"}},
		{"includers", map[string]any{"file": "ops.h"}, []string{"a.c"}},
		{"macro", map[string]any{"names": []string{"LIMIT"}}, []string{"4"}},
		{"expand", map[string]any{"expr": "LIMIT + 1"}, []string{"= 4 + 1"}},
		{"impact", map[string]any{"word": "helper", "signature": true}, []string{"changing the signature of helper", "calls ("}},
		{"enum", map[string]any{"name": "state_t"}, []string{"ST_IDLE = 0", "ST_BUSY = 4", "waiting"}},
		{"value", map[string]any{"value": "0x4"}, []string{"ST_BUSY", "LIMIT"}},
		{"structure", map[string]any{}, nil},
		{"cycles", map[string]any{}, []string{"recursion under"}},
		{"cycles", map[string]any{"includes": true}, []string{"include cycles under"}},
		{"hooks", map[string]any{}, []string{"on_done", "called hook.c:6 [finish]"}},
		{"hubs", map[string]any{}, []string{"most callers", "helper"}},
		{"locks", map[string]any{"word": "a_read"}, []string{"locks in a_read", "acquire / release (0)", "heuristic"}},
		{"callers", map[string]any{"word": "helper", "held": true}, []string{"held: none seen"}},
		{"raises", map[string]any{"word": "entry"}, []string{"error sites reachable from entry", "no error site seen"}},
		{"exits", map[string]any{"word": "run"}, []string{"exits of run", "return o->read(state);"}},
		{"hubs", map[string]any{"headers": true}, []string{"ops.h"}},
		{"callers", map[string]any{"word": "helper", "format": "mermaid"}, []string{"flowchart LR", "n_a_read --> n_helper"}},
		{"includers", map[string]any{"file": "ops.h", "format": "dot"}, []string{`"a.c" -> "ops.h";`}},
		{"includes", map[string]any{"file": "a.c", "format": "mermaid"}, []string{"n_a_c --> n_ops_h"}},
		{"path", map[string]any{"from": "entry", "to": "helper", "format": "dot"}, []string{"digraph", `"run" -> "a_read" [label="via .read", style=dashed]`}},
	}
	seen := map[string]bool{"index": true}
	for _, c := range cases {
		seen[c.tool] = true
		out := call(t, cs, c.tool, c.args)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s %v: missing %q in\n%s", c.tool, c.args, w, out)
			}
		}
	}
	for n := range names {
		if !seen[n] {
			t.Errorf("tool %s is not exercised by this test", n)
		}
	}
}

// json=true は文章の代わりに JSON を返す。max_chars は文章を縮める。
func TestJSONAndBudget(t *testing.T) {
	cs, _ := connect(t)
	call(t, cs, "index", nil)
	out := call(t, cs, "def", map[string]any{"words": []string{"helper"}, "json": true})
	if !strings.HasPrefix(strings.TrimSpace(out), "[") && !strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Errorf("json=true did not return JSON: %s", out)
	}
	out = call(t, cs, "read", map[string]any{"file": "a.c", "max_chars": 300})
	if len(out) > 300 || !strings.Contains(out, "output cut") {
		t.Errorf("max_chars=300 gave %d chars:\n%s", len(out), out)
	}
	// JSON も max_chars に収め（詰めて書く）、読める JSON のまま、落とした数を output_cut で言う
	out = call(t, cs, "read", map[string]any{"file": "a.c", "json": true, "max_chars": 300})
	if len(out) > 300 || !json.Valid([]byte(out)) || !strings.Contains(out, `"output_cut"`) {
		t.Errorf("json with max_chars=300 gave %d chars:\n%s", len(out), out)
	}
}

// refs の group で sample: 0 を明示すると、位置を付けない（書かなければ 1 つ付ける）
func TestRefsGroupSampleZero(t *testing.T) {
	cs, _ := connect(t)
	call(t, cs, "index", nil)
	one := call(t, cs, "refs", map[string]any{"word": "state", "group": "func"})
	zero := call(t, cs, "refs", map[string]any{"word": "state", "group": "func", "sample": 0})
	if !strings.Contains(one, "a.c:") || strings.Contains(zero, "a.c:2") {
		t.Errorf("sample default:\n%s\nsample 0:\n%s", one, zero)
	}
}

func TestIndexRejectsUnknownOnly(t *testing.T) {
	cs, _ := connect(t)
	r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "index", Arguments: map[string]any{"only": "bogus"}})
	if err == nil && (r == nil || !r.IsError) {
		t.Errorf("only=bogus was accepted: %+v", r)
	}
}

// 索引が古いことの注意の段落も max_chars の内に数える
func TestReserveForWarning(t *testing.T) {
	w := "warning: stale"
	if got := reserveFor(JSONOpt{MaxChars: 300}, w); got.MaxChars != 300-len(w) {
		t.Errorf("max_chars 300: got %d", got.MaxChars)
	}
	if got := reserveFor(JSONOpt{}, w); got.MaxChars != 0 {
		t.Errorf("no cap (0): got %d", got.MaxChars)
	}
	if got := reserveFor(JSONOpt{MaxChars: 5}, w); got.MaxChars != 1 {
		t.Errorf("tiny budget: got %d", got.MaxChars)
	}
	if got := reserveFor(JSONOpt{MaxChars: 300}, ""); got.MaxChars != 300 {
		t.Errorf("no warning: got %d", got.MaxChars)
	}
	// JSON も上限で切るので、注意の分を先に引く
	if got := reserveFor(JSONOpt{JSON: true, MaxChars: 300}, w); got.MaxChars != 300-len(w) {
		t.Errorf("json: got %d", got.MaxChars)
	}
}

// unused の説明は、実装が maybe に分ける場合があるのに static を「確実」とは言わない
func TestUnusedDescriptionMatchesMaybe(t *testing.T) {
	cs, _ := connect(t)
	lt, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range lt.Tools {
		if tool.Name != "unused" {
			continue
		}
		d := strings.ToLower(tool.Description)
		if strings.Contains(d, "exact") {
			t.Errorf("unused claims exactness although some rows are only maybe: %s", tool.Description)
		}
		if !strings.Contains(d, "maybe") || !strings.Contains(d, "not that deleting it is proven safe") {
			t.Errorf("unused does not say that rows can be maybe and are not a proof of safe deletion: %s", tool.Description)
		}
		return
	}
	t.Fatal("no unused tool")
}

// structure の depth / files / from+to。地図は index only=structure で作る。
func TestStructureOptions(t *testing.T) {
	cs, _ := connectTree(t, map[string]string{
		"core/init.c":    "int core_init(void) { return 0; }\nint core_step(void) { return 1; }\n",
		"net/tcp/send.c": "int core_init(void);\nint core_step(void);\nint net_send(void) { return core_init() + core_step(); }\n",
		"net/tcp/recv.c": "int core_step(void);\nint net_recv(void) { return core_step(); }\n",
	})
	call(t, cs, "index", map[string]any{"only": "gtags"})
	before := call(t, cs, "structure", map[string]any{"from": "net", "to": "core", "depth": 1})
	if !strings.Contains(before, `index {"only":"structure"}`) {
		t.Errorf("before build:\n%s", before)
	}
	if out := call(t, cs, "index", map[string]any{"only": "structure"}); !strings.Contains(out, "structure map built") {
		t.Errorf("index only=structure:\n%s", out)
	}
	cases := []struct {
		args map[string]any
		want []string
	}{
		{map[string]any{"depth": 2}, []string{"folded at depth 2", "net/tcp>core/init.c:3"}},
		{map[string]any{"focus": "net", "files": true}, []string{"file by file", "net/tcp/send.c>core:2"}},
		{map[string]any{"from": "net", "to": "core", "depth": 1}, []string{"edge net>core (depth 1): 2 symbol(s)", "core_init  core/init.c  used by net/tcp/send.c", "def"}},
		{map[string]any{"from": "net", "to": "core", "depth": 1, "top": 1}, []string{"1 more symbol(s) not shown"}},
		{map[string]any{"from": "net", "to": "core", "depth": 1, "top": 1, "json": true}, []string{`"truncated":1`, `"total":2`, `"users":[`}},
	}
	for _, c := range cases {
		out := call(t, cs, "structure", c.args)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("structure %v: missing %q in\n%s", c.args, w, out)
			}
		}
	}
	for _, args := range []map[string]any{{"files": true}, {"depth": -1}, {"depth": 2, "focus": "net"}, {"to": "core"}} {
		r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "structure", Arguments: args})
		if err == nil && (r == nil || !r.IsError) {
			t.Errorf("structure %v was accepted", args)
		}
	}
}
