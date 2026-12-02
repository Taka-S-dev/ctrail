package render

import "testing"

// 切った知らせには、引いた後の予算でなく利用者の上限を書く
func TestReportLimit(t *testing.T) {
	cases := map[string]string{
		"... output cut at 380 characters: 3 more line(s) not shown\n": "... output cut at 400 characters: 3 more line(s) not shown\n",
		"cut at 380 characters: kept 2 of 9 edges":                     "cut at 400 characters: kept 2 of 9 edges",
		"JSON cut at 380 characters: 3 list item(s) left out (a: 3)":   "JSON cut at 400 characters: 3 list item(s) left out (a: 3)",
		"JSON could not be cut to 380 characters without breaking it":  "JSON could not be cut to 400 characters without breaking it",
		`{"a":1,"output_cut":{"max_chars":380,"omitted":{"a":3}}}`:     `{"a":1,"output_cut":{"max_chars":400,"omitted":{"a":3}}}`,
		"{\n  \"output_cut\": {\n    \"max_chars\": 380,\n":            "{\n  \"output_cut\": {\n    \"max_chars\": 400,\n",
		"  1234  memcpy(buf, src, 380); /* cut at 380 */\n":            "  1234  memcpy(buf, src, 380); /* cut at 380 */\n",
		`{"text":"max_chars","max_chars":380}`:                         `{"text":"max_chars","max_chars":380}`,
	}
	for in, want := range cases {
		if got := ReportLimit(in, 400); got != want {
			t.Errorf("ReportLimit(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	if got := ReportLimit("... output cut at 380 characters", 0); got != "... output cut at 380 characters" {
		t.Errorf("limit 0 changed the text: %q", got)
	}
}
