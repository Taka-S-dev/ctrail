package mcpserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// staleEngine は、索引（GTAGS）がソースより古い root の Engine を返す。
func staleEngine(t *testing.T) *engine.Engine {
	t.Helper()
	dir := t.TempDir()
	idx := filepath.Join(dir, "GTAGS")
	if err := os.WriteFile(idx, []byte("index"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(idx, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte("int x;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if e.StaleWarning() == "" {
		t.Fatal("setup: want the index reported as stale")
	}
	return e
}

func texts(r *mcp.CallToolResult) []string {
	var out []string
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			out = append(out, tc.Text)
		}
	}
	return out
}

// グラフで返すときも索引の注意を落とさない。グラフの段落は描けるまま
func TestGraphKeepsStaleWarning(t *testing.T) {
	e := staleEngine(t)
	r, _, err := outGraph(e, JSONOpt{}, GraphOpt{Format: "dot"}, struct{}{}, func() string { return "answer" }, func(string) string { return "digraph {}\n" })
	if err != nil {
		t.Fatal(err)
	}
	ts := texts(r)
	if len(ts) != 2 || ts[0] != "digraph {}\n" || ts[1] != e.StaleWarning() {
		t.Fatalf("want the graph untouched and the warning in its own paragraph, got %q", ts)
	}
}

// JSON で返すときは、注意を本体の "warnings" にも入れる
func TestJSONCarriesStaleWarning(t *testing.T) {
	e := staleEngine(t)
	r, _, err := outIndexed(e, JSONOpt{JSON: true}, map[string]any{"word": "x"}, func() string { return "answer" })
	if err != nil {
		t.Fatal(err)
	}
	ts := texts(r)
	var v struct {
		Word     string   `json:"word"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(ts[0]), &v); err != nil {
		t.Fatalf("want valid JSON, got %q: %v", ts[0], err)
	}
	if v.Word != "x" || len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], "older") {
		t.Errorf("want the warning in the JSON body, got %q", ts[0])
	}
	// 本体に入れたら別の段落は足さない（つないで読むと JSON でなくなる）
	if len(ts) != 1 {
		t.Errorf("want the warning only in the JSON body, got %d paragraphs: %q", len(ts), ts)
	}
	// 配列の答えには "warnings" を入れられないので、別の段落で添える
	r, _, err = outIndexed(e, JSONOpt{JSON: true}, []string{"x"}, func() string { return "answer" })
	if err != nil {
		t.Fatal(err)
	}
	if ts := texts(r); len(ts) != 2 || ts[1] != e.StaleWarning() {
		t.Errorf("array answer: want the warning in its own paragraph, got %q", ts)
	}
}

// max_chars は注意の段落も合わせた全部の文字数。小さすぎる値は断る
func TestMaxCharsCoversWarningOrIsRejected(t *testing.T) {
	e := staleEngine(t)
	long := func() string { return strings.Repeat("row of the answer\n", 100) }
	if _, _, err := outIndexed(e, JSONOpt{MaxChars: 10}, struct{}{}, long); err == nil {
		t.Error("max_chars=10 was accepted")
	}
	if _, _, err := out(JSONOpt{MaxChars: 10}, struct{}{}, long); err == nil {
		t.Error("max_chars=10 was accepted without the index")
	}
	r, _, err := outIndexed(e, JSONOpt{MaxChars: 300}, struct{}{}, long)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range texts(r) {
		n += len([]rune(s))
	}
	ts := texts(r)
	if n > 300 || ts[len(ts)-1] != e.StaleWarning() {
		t.Errorf("max_chars=300 returned %d characters, warning %q", n, ts[len(ts)-1])
	}
}
