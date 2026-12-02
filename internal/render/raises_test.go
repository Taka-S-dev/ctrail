package render

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// 重さごとに 20 行で切り、切った行は --level を勧める。--level を渡したら切らない
// （勧めたとおりにしても同じ 20 行が返るのでは、問い直しが無駄になる）
func TestRaisesLevelLiftsTheCap(t *testing.T) {
	var sites []engine.RaiseSite
	for i := 0; i < 30; i++ {
		sites = append(sites, engine.RaiseSite{Level: "ERROR", Func: "f", File: "a.c", Line: i + 1, Text: "elog(ERROR, \"x" + strconv.Itoa(i) + "\")"})
	}
	r := engine.RaisesResult{Func: "f", File: "a.c", Line: 1, Depth: 2, Total: 30, Groups: []engine.RaiseGroup{{Level: "ERROR", Sites: sites}}}
	if out := Raises(r); !strings.Contains(out, `10 more ERROR site(s) (--level "ERROR" lists them all)`) {
		t.Errorf("without --level:\n%s", out)
	}
	r.Filtered = true
	out := Raises(r)
	if strings.Contains(out, "more ERROR") || !strings.Contains(out, "x29") {
		t.Errorf("with --level every site must be listed:\n%s", out)
	}
}

// logsite --group が一部の組だけを見せるときは、--limit で増やせることを言う
func TestLogsiteGroupSaysLimit(t *testing.T) {
	r := engine.LogsiteResult{Stmts: 62, Group: "func", More: 48}
	for i := 0; i < 10; i++ {
		r.Groups = append(r.Groups, engine.LogGroup{Key: "f" + strconv.Itoa(i), Count: 1, Best: 1, File: "a.c", Line: i + 1})
	}
	if out := Logsite(r); !strings.Contains(out, "showing 10 of 58, --limit shows more") {
		t.Errorf("got\n%s", out)
	}
}
