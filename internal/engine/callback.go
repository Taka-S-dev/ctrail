package engine

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 関数を引数として渡し、受け取った関数がその引数を呼ぶ（コールバック）。
// `fire(on_event)` と `void fire(handler_t cb) { cb(1); }` で、on_event を実際に呼ぶのは
// fire の中の cb(1)。呼び出し元の一覧では、渡している行の下に、受け取った関数が
// その引数を呼んでいる行を付ける（qsort の比較関数、スレッドの入口、イベントの登録）。

// paramCall は、関数 fn の引数 #n を呼んでいる行。
type paramCall struct {
	fn       string
	file     string // root からの相対
	defLine  int
	callLine int
	text     string
	// relay は、受け取った関数を呼ばずに渡し直している関数（外側から > でつなぐ）
	relay string
}

var reCallOpen = regexp.MustCompile(`([A-Za-z_]\w*)\s*\(`)

// passedAt は、行 text の中で word を引数として渡している呼び出しの、関数名と引数の番号
// （1 始まり）を返す。`fire(on_event)`、`register(&ops, on_event, 0)`、`&on_event` も。
func passedAt(text, word string) (callee string, n int, ok bool) {
	// キャスト（`(handler_t)cb`、`(void *)&cb`）を付けて渡すこともある
	reWord := regexp.MustCompile(`^(?:\([^()]*\)\s*)*&?\s*\(?\s*` + regexp.QuoteMeta(word) + `\s*\)?$`)
	for _, m := range reCallOpen.FindAllStringSubmatchIndex(text, -1) {
		name := text[m[2]:m[3]]
		if name == word || cKeyword[name] || name == "if" || name == "while" || name == "for" || name == "switch" || name == "return" {
			continue
		}
		depth, start := 0, m[1]
		var args []string
		for i := m[1] - 1; i < len(text); i++ {
			switch text[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					args = append(args, text[start:i])
					i = len(text)
				}
			case ',':
				if depth == 1 {
					args = append(args, text[start:i])
					start = i + 1
				}
			}
		}
		for k, a := range args {
			if reWord.MatchString(strings.TrimSpace(a)) {
				return name, k + 1, true
			}
		}
	}
	return "", 0, false
}

// paramCalls は、関数 fn（定義は file）の中で引数 #n を呼んでいる行を返す。自分では呼ばず
// 別の関数へ渡し直している（`kthread_create_on_node` → `__kthread_create_on_node`）なら、
// その先も 2 段まで追う。
func (e *Engine) paramCalls(ctx context.Context, fn string, n int, near string) []paramCall {
	return e.paramCallsDepth(ctx, fn, n, near, 0)
}

func (e *Engine) paramCallsDepth(ctx context.Context, fn string, n int, near string, depth int) []paramCall {
	l := e.linkageOf(ctx, fn)
	var def funcDef
	found := false
	for _, d := range l.defs {
		if !found || sameFile(d.File, near) {
			def, found = d, true
		}
	}
	if !found {
		return nil
	}
	abs := e.Abs(def.File)
	sc := scopeAt(abs, def.Line)
	if sc.start == 0 {
		return nil
	}
	pname := paramName(sc.lines, sc.start, n)
	if pname == "" {
		return nil
	}
	code := search.CodeLines(sc.lines)
	reCall := regexp.MustCompile(`(?:^|[^\w.>])(?:\(\s*\*\s*` + regexp.QuoteMeta(pname) + `\s*\)|` + regexp.QuoteMeta(pname) + `)\s*\(`)
	// シグネチャ（最初の { まで）は飛ばす。`int (*cb)(int)` は宣言で、呼び出しではない
	body := search.BodyOpenLine(code, sc.start, sc.end)
	var out []paramCall
	for i := body; i <= sc.end && i <= len(code); i++ {
		l := code[i-1]
		if i == body {
			if j := strings.Index(l, "{"); j >= 0 {
				l = l[j+1:]
			}
		}
		if !reCall.MatchString(l) {
			continue
		}
		out = append(out, paramCall{fn: fn, file: def.File, defLine: def.Line, callLine: i, text: strings.TrimSpace(sc.lines[i-1])})
		if len(out) == 3 {
			break
		}
	}
	if len(out) > 0 || depth >= 2 {
		return out
	}
	// 呼ばずに渡し直している所。同じ関数の同じ引数へ何行から渡し直していても、
	// 先で呼んでいる行は同じなので 1 回だけ追う
	relayed := map[string]bool{}
	for i := body; i <= sc.end && i <= len(code); i++ {
		g, k, ok := passedAt(code[i-1], pname)
		if !ok || g == fn || relayed[g+"#"+strconv.Itoa(k)] {
			continue
		}
		relayed[g+"#"+strconv.Itoa(k)] = true
		for _, pc := range e.paramCallsDepth(ctx, g, k, def.File, depth+1) {
			pc.relay = joinRelay(fn, pc.relay)
			out = append(out, pc)
		}
		if len(out) >= 3 {
			break
		}
	}
	return out
}

// joinRelay は渡し直している関数 fn を、その先の渡し直し rest の前につなぐ。
func joinRelay(fn, rest string) string {
	if rest == "" {
		return fn
	}
	return fn + ">" + rest
}

// paramName は start 行から始まる関数の n 番目の引数の名前（関数ポインタ `int (*cb)(int)`、
// typedef の `handler_t cb`、`void cb(int)` のどれでも）。
func paramName(lines []string, start, n int) string {
	var sig strings.Builder
	for i := start; i <= len(lines) && i < start+20; i++ {
		l := lines[i-1]
		if j := strings.Index(l, "{"); j >= 0 {
			sig.WriteString(l[:j])
			break
		}
		sig.WriteString(l + " ")
	}
	s := sig.String()
	open := sigParen(s)
	if open < 0 {
		return ""
	}
	depth, from := 0, open+1
	var args []string
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				args = append(args, s[from:i])
				i = len(s)
			}
		case ',':
			if depth == 1 {
				args = append(args, s[from:i])
				from = i + 1
			}
		}
	}
	if n < 1 || n > len(args) {
		return ""
	}
	a := args[n-1]
	if m := regexp.MustCompile(`\(\s*\*\s*([A-Za-z_]\w*)\s*\)`).FindStringSubmatch(a); m != nil {
		return m[1]
	}
	// 最後の識別子（配列の [] は外す）
	ids := regexp.MustCompile(`[A-Za-z_]\w*`).FindAllString(regexp.MustCompile(`\[[^\]]*\]`).ReplaceAllString(a, ""), -1)
	if len(ids) < 2 {
		return ""
	}
	return ids[len(ids)-1]
}

// callTextAround は file の line 行の呼び出しを、前後の行とつないで返す（コメントと文字列は
// 落とす）。引数が複数行にまたがる呼び出し（`register_cb(0,` の次の行の `cb);`）でも、
// 呼び出しの名前と引数の並びが 1 つの文字列に入る。
func callTextAround(absFile string, line int) string {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	code := search.CodeLines(lines)
	from, to := line-3, line+2
	if from < 1 {
		from = 1
	}
	if to > len(code) {
		to = len(code)
	}
	return strings.Join(code[from-1:to], " ")
}
