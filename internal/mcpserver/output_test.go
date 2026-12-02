package mcpserver

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// callResult は呼んで、段落の一覧を返す（誤りなら失敗）。
func callResult(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) []string {
	t.Helper()
	r, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	ts := texts(r)
	if r.IsError {
		t.Fatalf("%s returned an error: %q", name, ts)
	}
	return ts
}

// json=true の答えは、上限を超えても行で切らない（詰めた JSON は 1 行なので、切ると空に
// なる）。配列の答えに添える切った知らせの段落も、上限の内に数える
func TestJSONAnswerIsNeverLineCut(t *testing.T) {
	cs, _ := connect(t)
	call(t, cs, "index", nil)
	words := []string{"helper", "a_read", "run", "entry", "items", "finish", "report", "on_done", "a_ops"}
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"def", map[string]any{"words": words, "info": true}},
		{"exits", map[string]any{"word": "run"}},
		{"callers", map[string]any{"word": "helper"}},
		{"sym", map[string]any{"pattern": "."}},
	}
	for _, c := range cases {
		for _, max := range []int{300, 400} {
			c.args["json"], c.args["max_chars"] = true, max
			ts := callResult(t, cs, c.tool, c.args)
			if len(ts) == 0 || !json.Valid([]byte(strings.TrimSpace(ts[0]))) {
				t.Errorf("%s max_chars %d: the first paragraph is not JSON: %q", c.tool, max, ts)
				continue
			}
			total := 0
			for _, s := range ts {
				total += utf8.RuneCountInString(s)
			}
			if total > max && !strings.Contains(strings.Join(ts, "\n"), "could not be cut") {
				t.Errorf("%s max_chars %d: %d characters: %q", c.tool, max, total, ts)
			}
		}
	}
}

// manyCallers は shared を 60 の関数から呼ぶ木（答えが上限を超える）。
func manyCallers() map[string]string {
	tree := map[string]string{}
	for k, v := range testTree {
		tree[k] = v
	}
	var b strings.Builder
	b.WriteString("int shared(int x)\n{\n    return x;\n}\n")
	for i := 0; i < 60; i++ {
		b.WriteString("int user_" + strconv.Itoa(i) + "(void)\n{\n    return shared(" + strconv.Itoa(i) + ");\n}\n")
	}
	tree["users.c"] = b.String()
	return tree
}

// 切った知らせは渡した max_chars を言う（読み替えの分を引いた予算ではない）
func TestCutNoticeReportsTheGivenLimit(t *testing.T) {
	cs, _ := connectTree(t, manyCallers())
	call(t, cs, "index", nil)
	js := call(t, cs, "callers", map[string]any{"word": "shared", "json": true, "max_chars": 400})
	if !strings.Contains(js, `"max_chars":400`) {
		t.Errorf("json cut does not report 400:\n%s", js)
	}
	txt := call(t, cs, "callers", map[string]any{"word": "shared", "max_chars": 400})
	if !strings.Contains(txt, "output cut at 400 characters") {
		t.Errorf("text cut does not report 400:\n%s", txt)
	}
	g := call(t, cs, "callers", map[string]any{"word": "shared", "format": "dot", "max_chars": 400})
	if strings.Contains(g, "cut at 380") {
		t.Errorf("graph cut reports the budget:\n%s", g)
	}
}

// max_chars 0 は、グラフでも context の words でも切らない（文章と JSON と同じ）
func TestMaxCharsZeroDoesNotCutGraphs(t *testing.T) {
	tree := manyCallers()
	var b strings.Builder
	for i := 0; i < 2000; i++ {
		b.WriteString("int far_" + strconv.Itoa(i) + "_with_a_long_name_to_fill_the_graph(void)\n{\n    return shared(" + strconv.Itoa(i) + ");\n}\n")
	}
	tree["far.c"] = b.String()
	cs, _ := connectTree(t, tree)
	call(t, cs, "index", nil)
	g := call(t, cs, "callers", map[string]any{"word": "shared", "format": "mermaid", "max_chars": 0})
	if utf8.RuneCountInString(g) <= 24000 || strings.Contains(g, "cut at") {
		t.Errorf("max_chars 0 cut the graph to %d characters", utf8.RuneCountInString(g))
	}
	if d := call(t, cs, "callers", map[string]any{"word": "shared", "format": "mermaid"}); utf8.RuneCountInString(d) > 24000 {
		t.Errorf("the default should still cut at 24000: %d characters", utf8.RuneCountInString(d))
	}
}
