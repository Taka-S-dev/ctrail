package engine

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 呼び出し元が何を渡しているか（`callers F --arg N`）。「誰がここに NULL を渡すか」
// 「長さに何を渡すか」を、呼び出し元を 1 つずつ読まずに答える。

// ArgCount は渡している式ごとの数。
type ArgCount struct {
	Value string `json:"value"`
	Count int    `json:"count"`
	// Resolved は Value をマクロの値まで計算した数（Value そのものが数か、決まらなければ空）
	Resolved string `json:"resolved,omitempty"`
}

// argValueResolver は引数の式を整数に計算する関数を作る（ビルドの設定の値も使う）。
// 決まらなければ空。式そのものが整数のリテラルなら、その数。prefetch の式は先に並べて
// 計算しておく（名前を引くたびに索引のプロセスを待つので、1 つずつだと遅い）。
func (e *Engine) argValueResolver(ctx context.Context, prefetch []string) func(string) string {
	prof := e.ActiveProfile(ctx)
	eval := func(expr string, resolve func(string) (string, bool)) string {
		if n, ok := literalValue(expr); ok {
			return strconv.FormatInt(n, 10)
		}
		// 小文字だけの名前（ローカル変数や引数の名前）は定数ではないことが多く、引くたびに
		// 索引を待つので計算しない。名前の無い式・大文字を含む名前の式だけを計算する
		for _, w := range reFlag.FindAllString(reMacroLiteral.ReplaceAllString(expr, " "), -1) {
			if strings.ToLower(w) == w {
				return ""
			}
		}
		if n, ok := search.EvalConstExpr(expr, resolve, nil); ok {
			return strconv.FormatInt(n, 10)
		}
		return ""
	}
	// 先に計算する式は、ループだけが触る一覧に並べ、結果は位置ごとの枠に書く。memo は
	// 全部終わってから 1 か所で埋める（ゴルーチンから同じ map に書かない）
	var todo []string
	queued := map[string]bool{}
	for _, x := range prefetch {
		x = strings.TrimSpace(x)
		if x == "" || queued[x] {
			continue
		}
		queued[x] = true
		todo = append(todo, x)
	}
	vals := make([]string, len(todo))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, x := range todo {
		wg.Add(1)
		go func(i int, x string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			vals[i] = eval(x, search.ConstResolverProfile(ctx, e.Root, 24, prof))
		}(i, x)
	}
	wg.Wait()
	memo := make(map[string]string, len(todo))
	for i, x := range todo {
		memo[x] = vals[i]
	}
	var resolve func(string) (string, bool)
	return func(expr string) string {
		expr = strings.TrimSpace(expr)
		if v, ok := memo[expr]; ok {
			return v
		}
		if resolve == nil {
			resolve = search.ConstResolverProfile(ctx, e.Root, 200, prof)
		}
		v := eval(expr, resolve)
		memo[expr] = v
		return v
	}
}

// noteArgValues は呼び出しの行と、渡している式ごとの数に、マクロを計算した値を付ける
// （GIN_EXCLUSIVE と BUFFER_LOCK_EXCLUSIVE が同じ値だと分かるように）。
func (e *Engine) noteArgValues(ctx context.Context, ns []CallerNode, counts []ArgCount) {
	exprs := make([]string, 0, len(counts))
	for _, c := range counts {
		exprs = append(exprs, c.Value)
	}
	val := e.argValueResolver(ctx, exprs)
	shown := func(text, v string) string {
		if v == "" {
			return ""
		}
		if n, ok := literalValue(text); ok && strconv.FormatInt(n, 10) == v {
			return "" // 式そのものが数
		}
		return v
	}
	for i := range counts {
		counts[i].Resolved = shown(counts[i].Value, val(counts[i].Value))
	}
	var walk func([]CallerNode)
	walk = func(xs []CallerNode) {
		for i := range xs {
			if xs[i].Arg != "" {
				xs[i].ArgValue = shown(xs[i].Arg, val(xs[i].Arg))
			}
			for k := range xs[i].MoreCalls {
				m := &xs[i].MoreCalls[k]
				if m.Arg != "" {
					m.ArgValue = shown(m.Arg, val(m.Arg))
				}
			}
			walk(xs[i].Callers)
		}
	}
	walk(ns)
}

// filterArgValue は、引数が want に合う呼び出しだけを残す。合うのは、式の文字が want と
// 同じか、want を正規表現として全体が合うか、式と want のどちらもマクロの値まで計算できて
// 同じ数のとき。関数の行の最初の呼び出しが合わず、ほかの呼び出しが合えば、それを行にする。
// 引数が読めなかった呼び出しは外して数える。
func (e *Engine) filterArgValue(ctx context.Context, ns []CallerNode, want string) ([]CallerNode, int, int) {
	val := e.argValueResolver(ctx, []string{want})
	wantVal := val(want)
	re, err := regexp.Compile(`^(?:` + want + `)$`)
	if err != nil {
		re = nil
	}
	norm := func(s string) string { return strings.Join(strings.Fields(s), "") }
	match := func(text, v string) bool {
		if text == "" {
			return false
		}
		if norm(text) == norm(want) || re != nil && (re.MatchString(strings.TrimSpace(text)) || v != "" && re.MatchString(v)) {
			return true
		}
		if wantVal == "" {
			return false
		}
		if v == "" {
			v = val(text)
		}
		return v == wantVal
	}
	matched, unread := 0, 0
	var filter func([]CallerNode, bool) []CallerNode
	filter = func(xs []CallerNode, top bool) []CallerNode {
		out := xs[:0:0]
		for _, x := range xs {
			if x.Table {
				x.Callers = filter(x.Callers, false)
				if len(x.Callers) > 0 {
					out = append(out, x)
				}
				continue
			}
			if x.Func == "" && x.Arg == "" || !top && x.Arg == "" && x.Through == "" {
				// 登録の行や、引数を読まない行（上の段）は、合うかを決められない
				if top {
					unread++
				}
				continue
			}
			var keep []MoreCall
			for _, m := range x.MoreCalls {
				switch {
				case m.Arg == "":
					unread++
				case match(m.Arg, m.ArgValue):
					keep = append(keep, m)
				}
			}
			switch {
			case x.Arg != "" && match(x.Arg, x.ArgValue):
			case len(keep) > 0:
				// 最初に合った呼び出しを行にする
				m := keep[0]
				keep = keep[1:]
				x.CallLine, x.Text, x.Arg, x.ArgValue, x.When, x.Held = m.CallLine, m.Text, m.Arg, m.ArgValue, m.When, m.Held
			default:
				if x.Arg == "" {
					unread++
				}
				continue
			}
			x.MoreCalls = keep
			matched += 1 + len(keep)
			out = append(out, x)
		}
		return out
	}
	out := filter(ns, true)
	if out == nil {
		out = []CallerNode{}
	}
	return out, matched, unread
}

const argReadLines = 15

// stripCommentsKeepQuotes はコメントだけを空白に置き換え、文字列と文字はそのまま残す。
// 正規表現で先にコメントを消すと、`"http://x"` の // や `"a/*b"` の /* をコメントの
// 始まりと読んで、後ろの引数まで消してしまう。
func stripCommentsKeepQuotes(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	quote := byte(0)
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(text) {
				i++
				b.WriteByte(text[i])
			} else if c == quote || c == '\n' {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(text) && text[i+1] == '*' {
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				break
			}
			// 改行は残して、行の並びを変えない
			b.WriteString(strings.Repeat("\n", strings.Count(text[i:i+2+end], "\n")))
			b.WriteByte(' ')
			i += 2 + end + 1
			continue
		}
		if c == '/' && i+1 < len(text) && text[i+1] == '/' {
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
		}
		b.WriteByte(c)
	}
	return b.String()
}

// callArg は file の line 行から始まる name(...) の呼び出しの n 番目（1 始まり）の引数を返す。
// 呼び出しが複数行にまたがってもよい。読めなければ空。
func callArg(absFile string, line int, name string, n int) string {
	args, ok := callArgs(absFile, line, name)
	if !ok || n < 1 || n > len(args) {
		return ""
	}
	return strings.Join(strings.Fields(args[n-1]), " ")
}

// callArgs は file の line 行から始まる name(...) の呼び出しの引数を並べる。読めなければ false。
// 引数の無い呼び出し name() は 0 個。
func callArgs(absFile string, line int, name string) ([]string, bool) {
	return callArgsMatching(absFile, line, regexp.MustCompile(`\b`+regexp.QuoteMeta(name)+`\s*\(`))
}

// memberCallArgs は line 行から始まる、メンバー member を通す呼び出し（`p->m(...)`、
// `t[i].m(...)`、`(*p->m)(...)`）の引数を並べる。同じ名前の関数の定義が同じ行にあっても
// そちらを読まない。
func memberCallArgs(absFile string, line int, member string) ([]string, bool) {
	return callArgsMatching(absFile, line, regexp.MustCompile(`(?:->|\.)\s*`+regexp.QuoteMeta(member)+`\s*\)?\s*\(`))
}

// callArgsMatching は re（終わりが呼び出しの開き括弧）に最初に合う所の引数を並べる。
func callArgsMatching(absFile string, line int, re *regexp.Regexp) ([]string, bool) {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return nil, false
	}
	// 文字列と文字の引数（`"name"`、`'x'`）も値として数えるので、元の行からコメントだけを
	// 落として読む（CodeLines は文字列の中身を消す）。括弧と , は引用の外のものだけを数える
	end := line + argReadLines
	if end > len(lines) {
		end = len(lines)
	}
	text := stripCommentsKeepQuotes(strings.Join(lines[line-1:end], "\n"))
	loc := re.FindStringIndex(text)
	if loc == nil {
		return nil, false
	}
	depth := 0
	var args []string
	var cur strings.Builder
	quote := byte(0)
	for i := loc[1] - 1; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(text) {
				i++
				cur.WriteByte(text[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(', '[', '{':
			depth++
			if depth == 1 {
				continue
			}
		case ')', ']', '}':
			depth--
			if depth == 0 {
				args = append(args, cur.String())
				i = len(text)
				continue
			}
		case ',':
			if depth == 1 {
				args = append(args, cur.String())
				cur.Reset()
				continue
			}
		}
		if depth >= 1 {
			cur.WriteByte(c)
		}
	}
	if depth != 0 {
		return nil, false
	}
	if len(args) == 1 && strings.TrimSpace(args[0]) == "" {
		args = nil
	}
	return args, true
}

// noteArgs は1段目の呼び出し元に n 番目の引数を付け、値ごとの数を返す。
func (e *Engine) noteArgs(ns []CallerNode, name string, n int) []ArgCount {
	counts := map[string]int{}
	var note func(xs []CallerNode, callee string, top bool)
	note = func(xs []CallerNode, callee string, top bool) {
		for i := range xs {
			x := &xs[i]
			switch {
			case x.Through != "":
				x.Arg = callArg(e.Abs(x.File), x.CallLine, strings.TrimPrefix(x.Through, "."), n)
			case top && !x.Table && x.ViaMacro == "" && x.Func != "":
				x.Arg = callArg(e.Abs(x.File), x.CallLine, callee, n)
				// 同じ関数の中のほかの呼び出しも、1 回ずつ数える
				for k := range x.MoreCalls {
					m := &x.MoreCalls[k]
					m.Arg = callArg(e.Abs(x.File), m.CallLine, callee, n)
					if m.Arg != "" {
						counts[m.Arg]++
					}
				}
			}
			if x.Arg != "" {
				counts[x.Arg]++
			}
			// 表の下に付く「表を通して呼ぶ所」は、同じ引数の並びで呼ぶ
			if x.Table {
				note(x.Callers, callee, false)
			}
		}
	}
	note(ns, name, true)
	out := make([]ArgCount, 0, len(counts))
	for v, c := range counts {
		out = append(out, ArgCount{Value: v, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	return out
}
