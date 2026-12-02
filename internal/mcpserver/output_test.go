package mcpserver

import (
	"context"
	"encoding/json"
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
