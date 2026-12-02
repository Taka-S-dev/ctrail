package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// config.json の知らない鍵、型の違う値、書けない "op" は、黙って捨てずに言葉にする
func TestCheckConfig(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".ctrail"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(root, ".ctrail", "config.json"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"exlude": ["x"], "include": "inc", "progress_window": "false", "profile": {"defines": []},
		"locks": [{"func": "mylock", "op": "aquire"}, {"op": "release", "arg": "1"}]}`)
	got := strings.Join(CheckConfig(root), "\n")
	for _, want := range []string{
		`unknown key "exlude" is ignored (did you mean "exclude"?)`,
		`"include" must be a list of strings, not a string`,
		`"progress_window" should be true or false without quotes; "false" is read as false`,
		`unknown key "defines" in "profile" is ignored (did you mean "define"?)`,
		`not "aquire"; it is ignored (did you mean "acquire"?)`,
		`"locks" entry 2 has no "func"`,
		`"arg" must be a number`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	write(`{"exclude": ["x"],}`)
	if got := CheckConfig(root); len(got) != 1 || !strings.Contains(got[0], "not valid JSON at line 1, column 19") {
		t.Errorf("syntax error: %v", got)
	}
	write(`{"exclude": ["x"], "progress_window": false}`)
	if got := CheckConfig(root); len(got) != 0 {
		t.Errorf("valid config: %v", got)
	}
}
