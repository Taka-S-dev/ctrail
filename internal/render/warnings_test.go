package render

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAddJSONWarningsKeepsTheValueReadable(t *testing.T) {
	w := []string{"warning: the index is older than `a.c` <x>"}
	for _, in := range []string{"{\n  \"word\": \"f\",\n  \"hits\": []\n}\n", "{}\n"} {
		got, ok := AddJSONWarnings([]byte(in), w)
		var v map[string]any
		if !ok || json.Unmarshal(got, &v) != nil {
			t.Fatalf("%q: want valid JSON, got %q", in, got)
		}
		ws, _ := v["warnings"].([]any)
		if len(ws) != 1 || ws[0] != w[0] {
			t.Errorf("%q: want the warning in \"warnings\", got %q", in, got)
		}
	}
	arr := "[\n  {\"word\": \"f\"}\n]\n"
	if got, ok := AddJSONWarnings([]byte(arr), w); ok || string(got) != arr {
		t.Errorf("an array answer changed shape: %q", got)
	}
}

func TestGraphCommentIsAComment(t *testing.T) {
	if got := GraphComment("dot", "warning: stale"); got != "// warning: stale\n" {
		t.Errorf("dot: %q", got)
	}
	if got := GraphComment("mermaid", "warning: stale"); got != "%% warning: stale\n" {
		t.Errorf("mermaid: %q", got)
	}
	if GraphComment("dot", "") != "" || strings.Contains(GraphComment("dot", "a\nb"), "\nb") {
		t.Error("want no comment for no warning and every line commented")
	}
}
