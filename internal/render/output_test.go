package render

import (
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// exits は答えの要（解放せずに出る道）を先に書き、上の行と同じ条件の頭は繰り返さない
func TestExitsVerdictFirstAndConditionsFactored(t *testing.T) {
	long := []string{"!(fp == NULL)", "!(fread(&magic, 1, sizeof(magic), fp) != sizeof(magic))", "!(magic != RELCACHE_INIT_FILEMAGIC)", "in loop"}
	r := engine.ExitsResult{Func: "load", File: "a.c", Line: 1, End: 100,
		Exits: []engine.ExitStmt{
			{Line: 10, Kind: "goto", Text: "goto fail;", When: append(append([]string{}, long...), "if a")},
			{Line: 20, Kind: "goto", Text: "goto fail;", When: append(append([]string{}, long...), "!(a)", "if b")},
		},
		Acquires: []engine.Acquire{{Line: 5, Call: "palloc", Var: "p", Release: []string{"pfree"}}},
		Leaks: []engine.Leak{
			{Exit: 10, Kind: "goto", Label: "fail", Acquire: 5, Call: "palloc", Var: "p", Release: "pfree"},
			{Exit: 20, Kind: "goto", Label: "fail", Acquire: 5, Call: "palloc", Var: "p", Release: "pfree"},
		},
		Note: "heuristic"}
	out := Exits(r)
	verdict := strings.Index(out, "paths that may leave without the release")
	first := strings.Index(out, "goto fail;")
	if verdict < 0 || first < 0 || verdict > first {
		t.Errorf("want the verdict before the exit list:\n%s", out)
	}
	if !strings.Contains(out, "10,20 (2 exits) goto fail: after palloc p at 5, no pfree") {
		t.Errorf("want the leaks of one acquire on one line:\n%s", out)
	}
	if strings.Count(out, "fp == NULL") != 1 || !strings.Contains(out, "[when <first 4 of 10>; !(a); if b]") {
		t.Errorf("want the shared conditions written once:\n%s", out)
	}
}

// callers は見出しに数を書き、引数の値ごとの数を一覧より先に書く。--group で数だけにできる
func TestCallersCountsAndArgSummaryFirst(t *testing.T) {
	r := engine.CallersResult{Word: "LockBuffer", Engine: "gtags", Depth: 1, Arg: 2,
		Args: []engine.ArgCount{{Value: "BUFFER_LOCK_UNLOCK", Count: 3}},
		Callers: []engine.CallerNode{
			{Func: "f", File: "src/a/x.c", Line: 1, CallLine: 2, Arg: "BUFFER_LOCK_UNLOCK", MoreCalls: []engine.MoreCall{{CallLine: 3}}},
			{Func: "g", File: "src/a/y.c", Line: 1, CallLine: 2, Arg: "BUFFER_LOCK_UNLOCK"},
			{Func: "h", File: "src/b/z.c", Line: 1, CallLine: 2},
		}}
	out := Callers(r)
	if !strings.HasPrefix(out, "callers of LockBuffer (gtags, depth 1): 4 call(s) in 3 function(s) in 3 file(s)\narg 2 by value: BUFFER_LOCK_UNLOCK x3\n") {
		t.Errorf("want the counts and the arg summary first:\n%s", out)
	}
	g := CallersBy(r, "dir")
	if !strings.Contains(g, "src/a/  3 call(s) in 2 file(s)  f, g") || !strings.Contains(g, "src/b/  1 call(s) in 1 file(s)  h") {
		t.Errorf("want the calls counted per directory:\n%s", g)
	}
	// --value で絞ったときの値ごとの数は、絞る前の数だと言う（見出しは絞った後の数）
	r.Value = "BUFFER_LOCK_UNLOCK"
	if out := Callers(r); !strings.Contains(out, "\narg 2 by value, all 3 call(s) before --value: BUFFER_LOCK_UNLOCK x3\n") {
		t.Errorf("want the arg summary marked as counted before --value:\n%s", out)
	}
	if CheckCallersGroup("line") == nil || CheckCallersGroup("file") != nil {
		t.Error("want func, file and dir accepted and other groups refused")
	}
}
