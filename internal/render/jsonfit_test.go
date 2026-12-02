package render

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

type jfRow struct {
	File    string   `json:"file"`
	Line    int      `json:"line"`
	When    []string `json:"when,omitempty"`
	Callers []jfRow  `json:"callers,omitempty"`
}

type jfResult struct {
	Word    string  `json:"word"`
	Callers []jfRow `json:"callers"`
	Hint    string  `json:"hint,omitempty"`
}

func bigTree() jfResult {
	r := jfResult{Word: "palloc", Hint: "a -> b & c"}
	for i := 0; i < 60; i++ {
		row := jfRow{File: "src/backend/x.c", Line: i, When: []string{"if p->x"}}
		for j := 0; j < 30; j++ {
			row.Callers = append(row.Callers, jfRow{File: "src/backend/y.c", Line: j})
		}
		r.Callers = append(r.Callers, row)
	}
	return r
}

// JSON も上限に収め、読める JSON のままにして、落とした数を output_cut で言う。
// 深い段から落とし、いちばん上の一覧の頭を残す
func TestFitJSONCutsDeepListsFirst(t *testing.T) {
	r := bigTree()
	for _, indent := range []bool{false, true} {
		b, note, err := FitJSON(r, 4000, indent)
		if err != nil {
			t.Fatal(err)
		}
		if n := utf8.RuneCount(b); n > 4000 {
			t.Fatalf("indent=%v: got %d characters, want <= 4000", indent, n)
		}
		var got map[string]any
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("indent=%v: not valid JSON: %v\n%s", indent, err, b)
		}
		cut, ok := got[JSONCutKey].(map[string]any)
		if !ok || note == "" {
			t.Fatalf("indent=%v: want an output_cut field and a note, got %v / %q", indent, got[JSONCutKey], note)
		}
		om := cut["omitted"].(map[string]any)
		if om["callers[].callers"] == nil {
			t.Errorf("indent=%v: want the deep lists cut first, omitted=%v", indent, om)
		}
		if strings.Contains(string(b), string(rune(92))+"u003e") || !strings.Contains(string(b), "a -> b & c") {
			t.Errorf("indent=%v: want -> and & left readable", indent)
		}
	}
	// 収まれば変えない（output_cut も付けない）
	b, note, _ := FitJSON(jfResult{Word: "x"}, 4000, false)
	if note != "" || strings.Contains(string(b), JSONCutKey) {
		t.Errorf("a small answer was marked cut: %s", b)
	}
}

// 配列の答え（欄を足せない）は、切ったことを note で返す
func TestFitJSONArrayAnswer(t *testing.T) {
	rows := bigTree().Callers
	b, note, err := FitJSON(rows, 2000, false)
	if err != nil {
		t.Fatal(err)
	}
	var got []any
	if err := json.Unmarshal(b, &got); err != nil || len(got) == 0 {
		t.Fatalf("want a valid, non-empty array: %v\n%s", err, b)
	}
	if utf8.RuneCount(b) > 2000 || !strings.Contains(note, "left out") {
		t.Errorf("len=%d note=%q", utf8.RuneCount(b), note)
	}
}
