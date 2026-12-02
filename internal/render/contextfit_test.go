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
	for _, want := range []string{"int big(int x)", "callee_0", "callee_7", "called by:", "caller_0", "caller_4", "not shown to fit the size limit (read a.c:"} {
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

// context A B C を上限に収めるとき、後の関数をまるごと落とさない。関数ごとに予算を割り、
// どれもシグネチャと上位の呼び出し元を残して、縮めた関数の名前を言う
func TestContextManyFitKeepsEveryFunction(t *testing.T) {
	mk := func(name string) engine.ContextResult {
		r := engine.ContextResult{Func: name, Def: engine.Def{File: name + ".c", Line: 1, Sig: "int " + name + "(void)"}, Lines: 300}
		var body []string
		for i := 1; i <= 300; i++ {
			body = append(body, fmt.Sprintf("\tx += some_long_expression_name_%d * another_value;", i))
		}
		r.Body = []engine.BodyChunk{{Start: 1, End: 300, Text: strings.Join(body, "\n")}}
		for i := 0; i < 5; i++ {
			r.Callers = append(r.Callers, engine.CallerNode{Func: fmt.Sprintf("%s_caller_%d", name, i), File: "b.c", CallLine: i + 1, Text: name + "();"})
		}
		return r
	}
	r := engine.ContextManyResult{Contexts: []engine.ContextResult{mk("first"), mk("second"), mk("third")}}
	out := Fit(ContextManyFit(r, 6000), 6000)
	if utf8.RuneCountInString(out) > 6000 {
		t.Errorf("over the limit: %d", utf8.RuneCountInString(out))
	}
	for _, want := range []string{"== first", "int second(void)", "== third", "int third(void)", "third_caller_0", "shortened to fit the size limit: first, second, third"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "output cut at") {
		t.Errorf("want each function shrunk, not the tail cut:\n%s", out)
	}
}
