package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/render"
)

// tools/call の前後で、引数をよくある書き違いから読み替え、入力の形の誤りを直し方の
// 分かる文にし、答えの CLI の書き方を MCP の引数の名前に直す。長くかかる問い合わせには
// 途中の知らせ（progress）を送る。

// aliases はツールごとの、よくある別名 → 本当の名前。本当の名前が無いときだけ読み替える。
var aliases = map[string]map[string]string{
	"def":       {"word": "words", "name": "words", "names": "words"},
	"macro":     {"word": "names", "name": "names", "words": "names"},
	"enum":      {"word": "name"},
	"message":   {"word": "name"},
	"unused":    {"dir": "scope"},
	"cycles":    {"dir": "scope"},
	"hooks":     {"dir": "scope"},
	"hubs":      {"dir": "scope"},
	"structure": {"dir": "focus"},
	"states":    {"word": "var"},
	"members":   {"word": "type", "name": "type"},
	"value":     {"word": "value"},
	"symbols":   {"path": "file"},
	"read":      {"path": "file", "line": "start"},
}

// moved は、別のツールへ移った引数。渡されたら移った先を言って断る。
var moved = map[string]map[string]string{
	"structure": {"build": `the map is built by the index tool now: call index {"only":"structure"}, then structure`},
}

// toolCalls は tools/call を包む middleware を返す。
func toolCalls(reg *registry, e *engine.Engine) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			cr, ok := req.(*mcp.CallToolRequest)
			if method != "tools/call" || !ok || cr.Params == nil {
				return next(ctx, method, req)
			}
			name := cr.Params.Name
			ts := reg.tools[name]
			if ts == nil {
				return next(ctx, method, req)
			}
			args, max, err := reg.normalize(name, cr.Params.Arguments, e)
			if err != nil {
				return errorResult(name + ": " + err.Error()), nil
			}
			cr.Params.Arguments = args
			stop := heartbeat(ctx, cr, name)
			res, err := next(ctx, method, req)
			stop()
			if err != nil {
				return res, err
			}
			r, ok := res.(*mcp.CallToolResult)
			if !ok || r == nil {
				return res, err
			}
			for _, c := range r.Content {
				t, ok := c.(*mcp.TextContent)
				if !ok {
					continue
				}
				if r.IsError && strings.HasPrefix(t.Text, `validating "arguments"`) {
					t.Text = reg.validationError(name, t.Text)
					continue
				}
				t.Text = reg.wordingFor(name, t.Text, r.IsError)
				// 切った知らせには、読み替えの分を引いた予算でなく、渡された上限を書く
				t.Text = render.ReportLimit(t.Text, max)
			}
			if !r.IsError {
				fitResult(r, max)
			}
			return r, nil
		}
	}
}

func errorResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
}

// normalize は引数を読み替える: 別名を本当の名前に、配列を取る引数に渡された文字列を
// 1つの要素の配列に（"A,B" は level では分ける）、選べる値の大文字小文字を合わせる。
// file に渡されたファイルが無ければ、ここで read と同じ文で断る（OS の生の誤りを見せない）。
// パスの引数がルートの外を指せば断る。
func (r *registry) normalize(tool string, raw json.RawMessage, e *engine.Engine) (json.RawMessage, int, error) {
	ts := r.tools[tool]
	if ts == nil {
		return raw, 0, nil
	}
	m := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil {
			return raw, 0, nil // 形の誤りは SDK が言う
		}
		if m == nil {
			m = map[string]any{}
		}
	}
	changed := false
	for _, a := range ts.Args {
		if _, ok := m[a.Name]; !ok && a.Rule.quiet && a.Rule.def != nil {
			m[a.Name], changed = a.Rule.def, true
		}
	}
	for k := range m {
		if why, ok := moved[tool][k]; ok {
			return nil, 0, errors.New(k + " is not an argument of " + tool + "; " + why)
		}
	}
	for from, to := range aliases[tool] {
		if v, ok := m[from]; ok && ts.arg(from) == nil {
			if _, has := m[to]; !has {
				m[to] = v
			}
			delete(m, from)
			changed = true
		}
	}
	for _, a := range ts.Args {
		v, ok := m[a.Name]
		if !ok {
			continue
		}
		switch {
		case a.Type == "array":
			if s, ok := v.(string); ok {
				var items []any
				if len(a.Rule.enum) > 0 {
					for _, x := range strings.Split(s, ",") {
						items = append(items, strings.TrimSpace(x))
					}
				} else {
					items = []any{s}
				}
				v, changed = items, true
			}
			if xs, ok := v.([]any); ok && len(a.Rule.enum) > 0 {
				for i, x := range xs {
					if s, ok := x.(string); ok {
						if c := canonical(a.Rule.enum, s); c != s {
							xs[i], changed = c, true
						}
					}
				}
			}
			m[a.Name] = v
		case a.Type == "string" && len(a.Rule.enum) > 0:
			if s, ok := v.(string); ok {
				// "value, func" も value,func と読む
				s2 := strings.ReplaceAll(s, " ", "")
				if c := canonical(a.Rule.enum, s2); c != s {
					m[a.Name], changed = c, true
				}
			}
		}
	}
	if e != nil {
		// パスはルートの下に限る（paths.go）。file と diff_file は在ることも確かめる
		for _, a := range pathArgs {
			f, ok := m[a.name].(string)
			if !ok || f == "" || ts.arg(a.name) == nil {
				continue
			}
			if _, err := inRoot(e, f, a.must); err != nil {
				return nil, 0, err
			}
		}
	}
	// 答えの CLI の書き方を読み替えると少し長くなることがある。その分を先に max_chars から
	// 引いておき（300 を割らない範囲で）、読み替えた後で元の上限に収める
	max := 0
	if v, ok := m["max_chars"].(float64); ok && v > 0 {
		max = int(v)
		if margin := min(max/20, 300); max-margin >= render.MinMaxChars {
			m["max_chars"], changed = max-margin, true
		}
	} else if v, ok := m["max_chars"].(int); ok {
		max = v
		if margin := min(max/20, 300); max > 0 && max-margin >= render.MinMaxChars {
			m["max_chars"], changed = max-margin, true
		}
	}
	if !changed {
		return raw, max, nil
	}
	b, err := json.Marshal(m)
	return b, max, err
}

// fitResult は答えの段落を合わせて max 文字に収める（0 は切らない）。読み替えで超えたときは、
// 本体の末尾の hint や cut の行を残して、その前の行を落とす。JSON の答えは行で切らない
// （詰めて書いた JSON は 1 行なので、切ると空になるか、読めない JSON になる）。JSON は
// FitJSON がもう上限に収めてあり、収まらなかったときはそのことを別の段落で言っている
func fitResult(r *mcp.CallToolResult, max int) {
	if max <= 0 || len(r.Content) == 0 {
		return
	}
	n := utf8.RuneCountInString
	total := 0
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			total += n(t.Text)
		}
	}
	t, ok := r.Content[0].(*mcp.TextContent)
	if !ok || total <= max || isJSON(t.Text) {
		return
	}
	over := total - max
	lines := strings.Split(strings.TrimRight(t.Text, "\n"), "\n")
	tail := len(lines)
	for tail > 0 {
		l := lines[tail-1]
		if strings.HasPrefix(l, "hint:") || strings.HasPrefix(l, "warning:") || strings.HasPrefix(l, "... output cut") || strings.HasPrefix(l, "next:") {
			tail--
			continue
		}
		break
	}
	cut := tail
	for cut > 0 && over > 0 {
		cut--
		over -= n(lines[cut]) + 1
	}
	kept := append(append([]string{}, lines[:cut]...), lines[tail:]...)
	t.Text = strings.Join(kept, "\n") + "\n"
	if over > 0 {
		if k := n(t.Text) - over; k > 0 {
			t.Text = string([]rune(t.Text)[:k])
		}
	}
}

// isJSON は答えの文が JSON の値（オブジェクトか配列）か。
func isJSON(s string) bool {
	t := strings.TrimSpace(s)
	return (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) && json.Valid([]byte(t))
}

// canonical は vs の中で s と大文字小文字を除いて同じものを返す。無ければ s のまま。
func canonical(vs []string, s string) string {
	for _, v := range vs {
		if strings.EqualFold(v, s) {
			return v
		}
	}
	return s
}

var (
	reUnexpected = regexp.MustCompile(`unexpected additional properties \[([^\]]*)\]`)
	reRatio      = regexp.MustCompile(`\b(-?\d+)/1\b`)
	reFloat      = regexp.MustCompile(`\b(\d+)\.0+\b`)
	reMaximum    = regexp.MustCompile(`([a-z_]+): maximum: (-?\d+) is greater than (-?\d+)`)
	reMinimum    = regexp.MustCompile(`([a-z_]+): minimum: (-?\d+) is less than (-?\d+)`)
	reValidating = regexp.MustCompile(`validating (?:"arguments": )?(?:validating )?(?:root|/properties/([a-z_]+)(?:/items/\d+)?): `)
)

// validationError は SDK の入力の形の誤りを、引数の一覧と直し方を添えた文にする。
func (r *registry) validationError(tool, msg string) string {
	ts := r.tools[tool]
	var fix []string
	if m := reUnexpected.FindStringSubmatch(msg); m != nil {
		var bad []string
		_ = json.Unmarshal([]byte("["+m[1]+"]"), &bad)
		for _, b := range bad {
			s := "unknown argument " + b
			if c := closest(ts.names(), b); c != "" {
				s += " (did you mean " + c + "?)"
			}
			fix = append(fix, s)
		}
	}
	text := reValidating.ReplaceAllStringFunc(msg, func(s string) string {
		if sm := reValidating.FindStringSubmatch(s); sm[1] != "" {
			return sm[1] + ": "
		}
		return ""
	})
	// 数は 9/1 や 5.000000 と出るので、ふつうの書き方にする
	text = reRatio.ReplaceAllString(text, "$1")
	text = reFloat.ReplaceAllString(text, "$1")
	// "depth: maximum: 6 is greater than 5" は、渡した値と範囲が分かる文にする
	text = reMaximum.ReplaceAllString(text, "$1 $2 is over the maximum, $3")
	text = reMinimum.ReplaceAllString(text, "$1 $2 is under the minimum, $3")
	text = strings.TrimSpace(text)
	if len(fix) > 0 {
		text = strings.Join(fix, "; ")
	}
	return tool + ": " + text + ". Arguments: " + ts.usage()
}

// closest は名前の一覧から bad に近いもの（一方がもう一方を含む、または2文字以内の違い）を返す。
func closest(names []string, bad string) string {
	type cand struct {
		n string
		d int
	}
	var cs []cand
	for _, n := range names {
		switch {
		case strings.HasPrefix(n, bad) || strings.HasPrefix(bad, n):
			cs = append(cs, cand{n, 0})
		default:
			if d := editDistance(n, bad); d <= 2 {
				cs = append(cs, cand{n, d})
			}
		}
	}
	if len(cs) == 0 {
		return ""
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].d < cs[j].d })
	return cs[0].n
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
