package render

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// --max-chars は本体から縮め、呼び出し先と呼び出し元の上位を残す。
func TestContextFitShrinksBodyFirst(t *testing.T) {
	r := engine.ContextResult{Func: "big", Def: engine.Def{File: "a.c", Line: 1, Sig: "int big(int x)"}, Lines: 400}
	var body []string
	for i := 1; i <= 400; i++ {
		body = append(body, fmt.Sprintf("\tx += some_long_expression_name_%d * another_value;", i))
	}
	r.Body = []engine.BodyChunk{{Start: 1, End: 400, Text: strings.Join(body, "\n")}}
	for i := 0; i < 20; i++ {
		r.Callees = append(r.Callees, engine.Callee{Name: fmt.Sprintf("callee_%d", i), CallLine: i + 2, Confidence: "high"})
	}
	for i := 0; i < 10; i++ {
		r.Callers = append(r.Callers, engine.CallerNode{Func: fmt.Sprintf("caller_%d", i), File: "b.c", CallLine: i + 1, Text: "big(1);"})
	}
	out := Fit(ContextFit(r, 2000), 2000)
	if utf8.RuneCountInString(out) > 2000 {
		t.Errorf("over the limit: %d", utf8.RuneCountInString(out))
	}
	for _, want := range []string{"int big(int x)", "callee_0", "callee_7", "called by:", "caller_0", "caller_4", "not shown to fit --max-chars (read a.c:"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "output cut at") {
		t.Errorf("the generic cut was needed:\n%s", out)
	}
	if full := ContextFit(r, 0); !strings.Contains(full, "some_long_expression_name_400") {
		t.Error("without a limit the whole body is shown")
	}
}
