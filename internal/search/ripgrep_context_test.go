package search

import (
	"fmt"
	"strings"
	"testing"
)

// rg --json の出力を組み立てる（1行1イベント）。
func rgEvents(path string, events ...string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"begin","data":{"path":{"text":%q}}}`+"\n", path)
	for _, e := range events {
		b.WriteString(e)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, `{"type":"end","data":{"path":{"text":%q}}}`+"\n", path)
	return []byte(b.String())
}

func rgCtx(path string, line int, text string) string {
	return fmt.Sprintf(`{"type":"context","data":{"path":{"text":%q},"lines":{"text":%q},"line_number":%d}}`, path, text+"\n", line)
}

func rgMatch(path string, line int, text string) string {
	return fmt.Sprintf(`{"type":"match","data":{"path":{"text":%q},"lines":{"text":%q},"line_number":%d,"submatches":[{"start":0,"end":1}]}}`, path, text+"\n", line)
}

func lines(t *testing.T, data []byte, ctx int) [][]int {
	t.Helper()
	ms, err := parseOutput(data, "x", ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]int
	for _, m := range ms {
		var ls []int
		for _, s := range m.Snippet {
			ls = append(ls, s.Line)
		}
		out = append(out, ls)
	}
	return out
}

// 離れた2つのヒット: 間の行は、後ろの行か前の行か、それぞれの範囲で分かれる。
func TestContextGoesToTheRightHit(t *testing.T) {
	p := "a.c"
	data := rgEvents(p,
		rgCtx(p, 6, "x"), rgMatch(p, 7, "hit"), rgCtx(p, 8, "x"),
		rgCtx(p, 16, "x"), rgMatch(p, 17, "hit"), rgCtx(p, 18, "x"),
	)
	got := fmt.Sprint(lines(t, data, 1))
	if got != "[[6 7 8] [16 17 18]]" {
		t.Errorf("snippets = %s, want [[6 7 8] [16 17 18]]", got)
	}
}

// 近い2つのヒット: 両方の範囲に入る行は両方に付く。
func TestSharedContextGoesToBoth(t *testing.T) {
	p := "a.c"
	data := rgEvents(p,
		rgMatch(p, 7, "hit"), rgCtx(p, 8, "x"), rgMatch(p, 9, "hit"), rgCtx(p, 10, "x"),
	)
	got := fmt.Sprint(lines(t, data, 1))
	if got != "[[7 8] [8 9 10]]" {
		t.Errorf("snippets = %s, want [[7 8] [8 9 10]]", got)
	}
}
