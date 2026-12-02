package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// callErr は呼んで、誤りとして返った文を返す（誤りでなければ失敗）。
func callErr(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return err.Error()
	}
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	if !r.IsError {
		t.Fatalf("%s %v was accepted: %s", name, args, b.String())
	}
	return b.String()
}

// 範囲の外や知らない値は、黙って丸めたり空の答えにしたりせず、直し方の分かる誤りにする
func TestArgumentsOutOfRangeAreRejected(t *testing.T) {
	cs, _ := connect(t)
	call(t, cs, "index", nil)
	cases := []struct {
		tool string
		args map[string]any
		want []string
	}{
		{"callers", map[string]any{"word": "helper", "depth": 9}, []string{"depth 9 is over the maximum, 5", "Arguments: word (string, required)"}},
		{"sym", map[string]any{"pattern": "a", "kind": "function"}, []string{"kind", "func|define"}},
		{"refs", map[string]any{"word": "state", "group": "func", "sample": 5}, []string{"sample"}},
		{"ifdef", map[string]any{"file": "a.c", "line": 0}, []string{"line 0 is under the minimum, 1"}},
		{"includes", map[string]any{"file": "a.c", "count": true}, []string{"unknown argument count"}},
		{"callers", map[string]any{"name": "helper"}, []string{"unknown argument name", "Arguments: word"}},
		{"def", map[string]any{"wrods": []string{"helper"}}, []string{"unknown argument wrods (did you mean words?)"}},
		{"context", map[string]any{}, []string{"pass word", "file and line"}},
		{"body", map[string]any{"file": "nope.c", "line": 3}, []string{"nope.c not found"}},
		{"structure", map[string]any{"build": true}, []string{`index {"only":"structure"}`}},
		{"impact_diff", map[string]any{}, []string{"diff_file"}},
		{"states", map[string]any{"var": "state", "type": "ops"}, []string{"ops has no member named state", "read"}},
	}
	for _, c := range cases {
		out := callErr(t, cs, c.tool, c.args)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s %v: missing %q in\n%s", c.tool, c.args, w, out)
			}
		}
		if strings.Contains(out, "validating root") || strings.Contains(out, "GetFileAttributesEx") {
			t.Errorf("%s %v: raw error text:\n%s", c.tool, c.args, out)
		}
	}
}

// よくある書き違い（def の word、文字列の words、小文字の level）はそのまま通す
func TestArgumentAliases(t *testing.T) {
	cs, _ := connect(t)
	call(t, cs, "index", nil)
	if out := call(t, cs, "def", map[string]any{"word": "helper"}); !strings.Contains(out, "a.c:3") {
		t.Errorf("def word: %s", out)
	}
	if out := call(t, cs, "def", map[string]any{"words": "helper"}); !strings.Contains(out, "a.c:3") {
		t.Errorf("def words as a string: %s", out)
	}
	if out := call(t, cs, "macro", map[string]any{"name": "LIMIT"}); !strings.Contains(out, "4") {
		t.Errorf("macro name: %s", out)
	}
	call(t, cs, "raises", map[string]any{"word": "entry", "level": "error,fatal"})
	call(t, cs, "refs", map[string]any{"word": "state", "group": "value, func"})
	call(t, cs, "callers", map[string]any{"word": "helper", "config": "ops.h"})
}

// max_chars 0 は CLI と同じく切らない。書かなければ 24000。search の limit 0 は全部
func TestMaxCharsZeroAndSearchLimitZero(t *testing.T) {
	tree := map[string]string{}
	for k, v := range testTree {
		tree[k] = v
	}
	var b strings.Builder
	for i := 0; i < 150; i++ {
		b.WriteString("int needle_v" + strings.Repeat("x", 3) + ";\n")
	}
	tree["many.c"] = b.String()
	cs, _ := connectTree(t, tree)
	all := call(t, cs, "search", map[string]any{"pattern": "needle_v", "limit": 0})
	if !strings.Contains(all, "150 hit(s)") || strings.Contains(all, "more from") {
		t.Errorf("limit 0 did not return every hit:\n%s", all[:200])
	}
	def := call(t, cs, "search", map[string]any{"pattern": "needle_v"})
	if !strings.Contains(def, "offset=100") {
		t.Errorf("default limit should stop at 100 and page with offset=100:\n%s", def[:300])
	}
	cut := call(t, cs, "read", map[string]any{"file": "many.c", "max_chars": 300})
	if !strings.Contains(cut, "continue with start=") {
		t.Errorf("read cut should say where to continue:\n%s", cut)
	}
	whole := call(t, cs, "read", map[string]any{"file": "many.c", "max_chars": 0})
	if strings.Contains(whole, "output cut") || !strings.Contains(whole, "150\t") {
		t.Errorf("max_chars 0 cut the answer:\n%s", whole[len(whole)-200:])
	}
}

// impact_diff はパッチのファイルとビルドの設定を受ける（CLI の impact --diff FILE と同じ）
func TestImpactDiffFileAndProfile(t *testing.T) {
	cs, root := connect(t)
	call(t, cs, "index", nil)
	patch := "--- a/a.c\n+++ b/a.c\n@@ -5,1 +5,1 @@\n-    return x;\n+    return x + LIMIT;\n"
	if err := os.WriteFile(filepath.Join(root, "change.diff"), []byte(patch), 0o644); err != nil {
		t.Fatal(err)
	}
	out := call(t, cs, "impact_diff", map[string]any{"diff_file": "change.diff", "only_built": true, "defines": []string{"X=1"}})
	if !strings.Contains(out, "helper") {
		t.Errorf("impact_diff diff_file:\n%s", out)
	}
	callErr(t, cs, "impact_diff", map[string]any{"diff_file": "change.diff", "diff": patch})
}

// 索引が無いと callers は文字の走査だけになる。そのことを言う
func TestCallersWithoutIndexSaysSo(t *testing.T) {
	cs, _ := connect(t)
	out := call(t, cs, "callers", map[string]any{"word": "helper"})
	if !strings.Contains(out, "no gtags index") || !strings.Contains(out, "the index tool") || strings.Contains(out, "`ctrail index`") {
		t.Errorf("callers without an index:\n%s", out)
	}
}

// CLI の書き方（--dir、`ctrail index --update`）を MCP の引数の書き方に直す。ソースの行は触らない
func TestWordingForMCP(t *testing.T) {
	reg := newRegistry()
	reg.tools["refs"] = schemaOf[refsIn]("refs")
	reg.tools["callers"] = schemaOf[callersIn]("callers")
	reg.tools["index"] = schemaOf[indexIn]("index")
	reg.tools["search"] = schemaOf[searchIn]("search")
	reg.tools["raises"] = schemaOf[raisesIn]("raises")
	reg.tools["macro"] = schemaOf[macroIn]("macro")
	reg.tools["read"] = schemaOf[readIn]("read")
	reg.tools["path"] = schemaOf[pathIn]("path")
	reg.tools["logsite"] = schemaOf[logsiteIn]("logsite")
	cases := []struct{ tool, in, want string }{
		{"refs", "hint: capped: 100 of 300; narrow with --filter, --assign, --read or --dir (they apply before the cap), or use --group",
			"hint: capped: 100 of 300; narrow with filter, assign=true, read=true or dir (they apply before the cap), or use group"},
		{"refs", "warning: the gtags index is older than some sources; update it with `ctrail index --update`",
			`warning: the gtags index is older than some sources; update it with index {"update":true}`},
		{"path", "hint: no path; next: `callers XLogInsert --depth 3` to search from the other end",
			`hint: no path; next: callers {"word":"XLogInsert","depth":3} to search from the other end`},
		{"raises", `  ... 4 more ERROR site(s) (--level "ERROR", or --json for all)`,
			`  ... 4 more ERROR site(s) (level=["ERROR"], or json=true for all)`},
		{"macro", "hint: set by configure: pass --define BLCKSZ=VALUE or --config with the generated header",
			`hint: set by configure: pass defines=["BLCKSZ=VALUE"] or config with the generated header`},
		{"search", `12 hit(s) for "x"; more from --offset 10`, `12 hit(s) for "x"; more from offset=10`},
		{"logsite", `62 place(s) (searched for "x"; showing 10 of 58, --limit shows more)`, `62 place(s) (searched for "x"; showing 10 of 58, limit shows more)`},
		{"path", "hint: `--all` lists other routes, and `path` on a middle function narrows it",
			"hint: `all=true` lists other routes, and the path tool on a middle function narrows it"},
		{"refs", "warning: the index is missing; run `ctrail index`", "warning: the index is missing; run the index tool"},
		{"callers", "      ... 19 line(s) skipped (read src/a.c:2133-2151)", `      ... 19 line(s) skipped (read {"file":"src/a.c","start":2133,"end":2151})`},
		{"callers", "--value needs --arg N (the argument to compare)", "value needs arg=N (the argument to compare)"},
		// ソースの行は書き換えない
		{"callers", "  f  a.c:3  call 5: while (--depth > 0) g(--limit);", "  f  a.c:3  call 5: while (--depth > 0) g(--limit);"},
		{"read", "12\t\tx = --dir;\n... output cut at 300 characters: 9 more line(s) not shown\n... narrow the question (a directory, a file, a FILE:LINE)",
			"12\t\tx = --dir;\n... output cut at 300 characters: 9 more line(s) not shown\n... continue with start=13"},
	}
	for _, c := range cases {
		isErr := !strings.HasPrefix(c.in, " ") && strings.HasPrefix(c.in, "--")
		if got := reg.wordingFor(c.tool, c.in, isErr); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.tool, got, c.want)
		}
	}
	js := "{\n  \"hint\": \"narrow with --dir\",\n  \"text\": \"x = --dir\"\n}"
	want := "{\n  \"hint\": \"narrow with dir\",\n  \"text\": \"x = --dir\"\n}"
	if got := reg.wordingFor("refs", js, false); got != want {
		t.Errorf("json:\n got %s\nwant %s", got, want)
	}
}

// 長くかかる問い合わせは、progressToken があれば途中で経過を知らせる
func TestSlowQuerySendsHeartbeat(t *testing.T) {
	old := heartbeatEvery
	heartbeatEvery = 20 * time.Millisecond
	defer func() { heartbeatEvery = old }()
	s := mcp.NewServer(&mcp.Implementation{Name: "t"}, nil)
	reg := newRegistry()
	s.AddReceivingMiddleware(toolCalls(reg, nil))
	addTool(s, reg, &mcp.Tool{Name: "slow", Description: "x"}, func(ctx context.Context, _ *mcp.CallToolRequest, in statusIn) (*mcp.CallToolResult, any, error) {
		time.Sleep(150 * time.Millisecond)
		return text("done"), nil, nil
	})
	var mu sync.Mutex
	var msgs []string
	c := mcp.NewClient(&mcp.Implementation{Name: "c"}, &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
		mu.Lock()
		msgs = append(msgs, r.Params.Message)
		mu.Unlock()
	}})
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := c.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	p := &mcp.CallToolParams{Name: "slow", Arguments: map[string]any{}}
	p.SetProgressToken("tok")
	if _, err := cs.CallTool(ctx, p); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(msgs) > 0 })
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(msgs[0], "slow: still working") {
		t.Errorf("heartbeat message: %q", msgs)
	}
}

// 読み替えで上限を超えたら、末尾の hint を残して本体の行を落とす
func TestFitResultKeepsHints(t *testing.T) {
	body := strings.Repeat("row of the answer\n", 20) + "hint: narrow with dir\n"
	r := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: body}, &mcp.TextContent{Text: "warning: stale"}}}
	fitResult(r, 300)
	ts := texts(r)
	n := 0
	for _, s := range ts {
		n += len([]rune(s))
	}
	if n > 300 || !strings.HasSuffix(ts[0], "hint: narrow with dir\n") || ts[1] != "warning: stale" {
		t.Errorf("%d chars: %q", n, ts)
	}
}
