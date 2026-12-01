package engine

import (
	"strconv"
	"strings"
)

// 式 1 つ（または文 1 つ）を、C のプリプロセッサと同じ決まりで文字の上だけ展開する。
// コンパイラを使わないので、マクロの定義は索引から引いたものを渡してもらう（lookup）。
//
// 置き換えは C の規格どおり: 引数は # と ## の隣でなければ先に展開してから入れる、
// # は文字列にする、## はつなぐ、__VA_ARGS__ と __VA_OPT__、GNU の `, ## __VA_ARGS__`。
// 再走査では、展開している最中のマクロは自分の展開の中でもう展開しない（字句ごとに
// 「展開済みの名前の集合」を持たせる、規格の説明でいう painted blue）。
// 定義が際限なく増えるもの（互いを呼び合う、巨大になる）は手数と字句の数で止める。

// ppTok はプリプロセッサの字句 1 つ。
type ppTok struct {
	text  string
	kind  byte // 'i' 名前、'n' 数、's' 文字列・文字、'p' 記号、'm' プレースマーカー（空の引数）
	space bool // 前に空白があった（出すときに空白を 1 つ入れる）
	// hide はこの字句の上で展開してはいけないマクロの名前（自分の展開から出てきた名前）
	hide map[string]bool
	// paste は定義の本体に書かれた ##（引数から入ってきた ## は演算子ではない）
	paste bool
	// lvl はこの字句を出した展開の深さ（式に書かれた字句は 0、その中のマクロの本体から
	// 出た字句は 1）。引数から入った字句は、書かれた所の深さのまま
	lvl int
}

// ppMacro は展開に使うマクロの定義 1 つ。
type ppMacro struct {
	Name     string
	Func     bool
	Params   []string
	Variadic bool // 最後の引数が ...（名前は __VA_ARGS__。GNU の `args...` なら args）
	Body     []ppTok
}

const (
	ppMaxSteps = 2000  // マクロを展開する回数の上限（引数の中も数える）
	ppMaxToks  = 50000 // 展開の途中で持つ字句の数の上限
)

// ppPuncts は 2 文字以上の記号（長いものから試す）。
var ppPuncts = []string{"...", "<<=", ">>=", "->", "++", "--", "<<", ">>", "<=", ">=", "==", "!=", "&&", "||",
	"*=", "/=", "%=", "+=", "-=", "&=", "^=", "|=", "##"}

func isIdentStart(c byte) bool { return c == '_' || c == '$' || (c|0x20) >= 'a' && (c|0x20) <= 'z' }
func isIdentChar(c byte) bool  { return isIdentStart(c) || c >= '0' && c <= '9' }

// lexPP は text を字句に分ける。コメントは空白として読む。継続行の \ と改行は先に除く。
func lexPP(text string) []ppTok {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\\\r\n", ""), "\\\n", "")
	var out []ppTok
	space := false
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			space = true
			i++
			continue
		case c == '/' && i+1 < len(text) && text[i+1] == '*':
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				i = len(text)
			} else {
				i += 2 + end + 2
			}
			space = true
			continue
		case c == '/' && i+1 < len(text) && text[i+1] == '/':
			for i < len(text) && text[i] != '\n' {
				i++
			}
			space = true
			continue
		}
		start := i
		kind := byte('p')
		switch {
		case isIdentStart(c):
			for i < len(text) && isIdentChar(text[i]) {
				i++
			}
			kind = 'i'
			// L"x"、u8"x"、U'x' は 1 つの文字列
			if p := text[start:i]; i < len(text) && (text[i] == '"' || text[i] == '\'') && (p == "L" || p == "u" || p == "U" || p == "u8") {
				i = quotedEnd(text, i)
				kind = 's'
			}
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(text) && text[i+1] >= '0' && text[i+1] <= '9':
			// pp-number: 数字か . で始まり、英数字・_・.・指数の符号が続く
			for i++; i < len(text); i++ {
				d := text[i]
				if (d == '+' || d == '-') && strings.ContainsRune("eEpP", rune(text[i-1])) {
					continue
				}
				if !isIdentChar(d) && d != '.' {
					break
				}
			}
			kind = 'n'
		case c == '"' || c == '\'':
			i = quotedEnd(text, i)
			kind = 's'
		default:
			i++
			for _, p := range ppPuncts {
				if strings.HasPrefix(text[start:], p) {
					i = start + len(p)
					break
				}
			}
		}
		out = append(out, ppTok{text: text[start:i], kind: kind, space: space})
		space = false
	}
	return out
}

// quotedEnd は text[i] の引用符で始まる文字列・文字の、閉じた次の位置（閉じなければ行の終わり）。
func quotedEnd(text string, i int) int {
	q := text[i]
	for i++; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case q:
			return i + 1
		case '\n':
			return i
		}
	}
	return len(text)
}

// renderPP は字句を文字に戻す。空白は元に空白があった所に 1 つだけ。空白が無くても、
// 並べると別の字句にくっついてしまう所（- と -、名前と名前）には空白を入れる。
func renderPP(ts []ppTok) string {
	var b strings.Builder
	var prev *ppTok
	for i := range ts {
		t := &ts[i]
		if t.kind == 'm' {
			continue
		}
		if prev != nil && (t.space || wouldMerge(*prev, *t)) {
			b.WriteByte(' ')
		}
		b.WriteString(t.text)
		prev = t
	}
	return b.String()
}

func wouldMerge(a, b ppTok) bool {
	if a.text == "" || b.text == "" {
		return false
	}
	if isIdentChar(a.text[len(a.text)-1]) && (isIdentChar(b.text[0]) || b.kind == 'n') {
		return true
	}
	if a.kind == 'p' && b.kind == 'p' {
		return len(lexPP(a.text+b.text)) == 1
	}
	return false
}

// parseDefine は継続行をつないだ #define の行を、展開に使う定義にする。
func parseDefine(line string) (ppMacro, bool) {
	s := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(s, "#") {
		return ppMacro{}, false
	}
	s = strings.TrimLeft(s[1:], " \t")
	if !strings.HasPrefix(s, "define") {
		return ppMacro{}, false
	}
	s = s[len("define"):]
	if s == "" || (s[0] != ' ' && s[0] != '\t') {
		return ppMacro{}, false
	}
	s = strings.TrimLeft(s, " \t")
	n := 0
	for n < len(s) && isIdentChar(s[n]) {
		n++
	}
	if n == 0 || !isIdentStart(s[0]) {
		return ppMacro{}, false
	}
	m := ppMacro{Name: s[:n]}
	s = s[n:]
	// 名前の直後（空白なし）の括弧だけが関数形式の引数
	if strings.HasPrefix(s, "(") {
		end := strings.IndexByte(s, ')')
		if end < 0 {
			return ppMacro{}, false
		}
		m.Func = true
		m.Params = []string{}
		for _, p := range strings.Split(s[1:end], ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if p == "..." {
				m.Variadic = true
				p = "__VA_ARGS__"
			} else if strings.HasSuffix(p, "...") {
				m.Variadic = true
				p = strings.TrimSpace(strings.TrimSuffix(p, "..."))
			}
			m.Params = append(m.Params, p)
		}
		s = s[end+1:]
	}
	m.Body = lexPP(s)
	for i := range m.Body {
		m.Body[i].paste = m.Body[i].kind == 'p' && m.Body[i].text == "##"
	}
	if len(m.Body) > 0 {
		m.Body[0].space = false
	}
	return m, true
}

// ppExpander は展開 1 回ぶんの状態。
type ppExpander struct {
	lookup func(name string) (*ppMacro, bool)
	// onStep は外側（式そのもの）でマクロを 1 つ展開するたびに呼ばれる。out は済んだ所、
	// in はまだ読んでいない所（先頭が今の展開の結果）
	onStep func(name string, inner []string, out, in []ppTok)
	// onNote は展開できなかった理由（引数の数が合わない、など）
	onNote func(string)
	steps  int
	// inner は今の外側の展開のうち、引数の中で展開したマクロの名前
	inner []string
	// stopped は上限で止めたこと（理由）
	stopped string
	// maxDepth が 1 以上なら、その深さより下（本体から出たマクロ）は展開しない
	maxDepth int
	// depthCut は maxDepth のために展開しなかったマクロの名前
	depthCut []string
}

func (x *ppExpander) over(n int) bool {
	if x.stopped != "" {
		return true
	}
	switch {
	case x.steps >= ppMaxSteps:
		x.stopped = "stopped after " + strconv.Itoa(ppMaxSteps) + " macro expansions"
	case n > ppMaxToks:
		x.stopped = "stopped at " + strconv.Itoa(ppMaxToks) + " tokens"
	}
	return x.stopped != ""
}

// expand は字句の並びを最後まで展開する。top は外側の式（手順を記録する）。
func (x *ppExpander) expand(ts []ppTok, top bool) []ppTok {
	var out []ppTok
	in := ts
	for len(in) > 0 {
		if x.over(len(out) + len(in)) {
			return append(out, in...)
		}
		t := in[0]
		if t.kind != 'i' || t.hide[t.text] {
			out = append(out, t)
			in = in[1:]
			continue
		}
		m, ok := x.lookup(t.text)
		if !ok {
			out = append(out, t)
			in = in[1:]
			continue
		}
		if x.maxDepth > 0 && t.lvl >= x.maxDepth && (!m.Func || len(in) > 1 && in[1].text == "(") {
			x.noteDepthCut(t.text)
			out = append(out, t)
			in = in[1:]
			continue
		}
		var body []ppTok
		rest := in[1:]
		if !m.Func {
			body = x.subst(m, nil, withHide(t.hide, t.text), t.lvl+1)
		} else {
			// 関数形式のマクロは、次の字句が ( のときだけ呼び出し
			if len(in) < 2 || in[1].kind != 'p' || in[1].text != "(" {
				out = append(out, t)
				in = in[1:]
				continue
			}
			args, closeAt, ok := collectArgs(in, 1, m)
			if !ok {
				// 閉じ括弧が見えない（文の途中で切れている）。そのまま残す
				out = append(out, t)
				in = in[1:]
				continue
			}
			if msg := argCountProblem(m, len(args)); msg != "" {
				if x.onNote != nil {
					x.onNote(msg)
				}
				out = append(out, t)
				in = in[1:]
				continue
			}
			// 呼び出しの名前と閉じ括弧の両方に付いている名前だけを引き継ぐ（規格どおり）
			hs := withHide(intersectHide(t.hide, in[closeAt].hide), t.text)
			if top {
				x.inner = nil
			}
			body = x.subst(m, args, hs, t.lvl+1)
			rest = in[closeAt+1:]
		}
		x.steps++
		if len(body) > 0 {
			body[0].space = t.space
		}
		in = append(body, rest...)
		if top && x.onStep != nil {
			x.onStep(m.Name, x.inner, out, in)
			x.inner = nil
		} else if !top {
			x.inner = append(x.inner, m.Name)
		}
	}
	return out
}

func (x *ppExpander) noteDepthCut(name string) {
	for _, n := range x.depthCut {
		if n == name {
			return
		}
	}
	x.depthCut = append(x.depthCut, name)
}

// argCountProblem は引数の数が定義に合わないときの言葉（合えば空）。
func argCountProblem(m *ppMacro, got int) string {
	want := len(m.Params)
	switch {
	case m.Variadic && got >= want-1:
		return ""
	case !m.Variadic && got == want:
		return ""
	}
	w := strconv.Itoa(want)
	if m.Variadic {
		w = "at least " + strconv.Itoa(want-1)
	}
	return m.Name + " takes " + w + " arguments, got " + strconv.Itoa(got) + "; left as is"
}

// collectArgs は ts[open] の ( から対応する ) までの引数を分ける。区切りは括弧の外の , だけ
// （{} や [] は区切りを守らない。規格どおり）。可変引数は残りを , ごと 1 つにまとめる。
func collectArgs(ts []ppTok, open int, m *ppMacro) (args [][]ppTok, closeAt int, ok bool) {
	depth := 0
	cur := []ppTok{}
	for i := open; i < len(ts); i++ {
		t := ts[i]
		if t.kind == 'p' {
			switch t.text {
			case "(":
				depth++
				if depth == 1 {
					continue
				}
			case ")":
				depth--
				if depth == 0 {
					args = append(args, cur)
					// 引数が無い呼び出し F() は 0 個
					if len(args) == 1 && len(args[0]) == 0 && len(m.Params) == 0 {
						args = nil
					}
					return args, i, true
				}
			case ",":
				if depth == 1 && !(m.Variadic && len(args) == len(m.Params)-1) {
					args = append(args, cur)
					cur = []ppTok{}
					continue
				}
			}
		}
		cur = append(cur, t)
	}
	return nil, 0, false
}

func withHide(h map[string]bool, name string) map[string]bool {
	out := make(map[string]bool, len(h)+1)
	for k := range h {
		out[k] = true
	}
	out[name] = true
	return out
}

func intersectHide(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		if b[k] {
			out[k] = true
		}
	}
	return out
}

func cloneToks(ts []ppTok) []ppTok { return append([]ppTok(nil), ts...) }

// subst はマクロの本体に引数を入れ、# と ## を済ませ、hs を全部の字句に足す。本体から出た
// 字句の深さは lvl にする。
func (x *ppExpander) subst(m *ppMacro, args [][]ppTok, hs map[string]bool, lvl int) []ppTok {
	idx := map[string]int{}
	for i, p := range m.Params {
		idx[p] = i
	}
	arg := func(i int) []ppTok {
		if i < len(args) {
			return args[i]
		}
		return nil
	}
	vaIndex := -1
	if m.Variadic {
		vaIndex = len(m.Params) - 1
	}
	expanded := map[int][]ppTok{}
	full := func(i int) []ppTok {
		if e, ok := expanded[i]; ok {
			return cloneToks(e)
		}
		e := x.expand(cloneToks(arg(i)), false)
		expanded[i] = e
		return cloneToks(e)
	}
	out := x.substBody(m, m.Body, idx, arg, full, vaIndex, lvl)
	// ## でつなぐ
	var res []ppTok
	for i := 0; i < len(out); i++ {
		t := out[i]
		if t.paste && len(res) > 0 && i+1 < len(out) {
			res = append(res[:len(res)-1], glue(res[len(res)-1], out[i+1])...)
			i++
			continue
		}
		res = append(res, t)
	}
	kept := res[:0]
	for _, t := range res {
		if t.kind == 'm' {
			continue
		}
		t.paste = false
		t.hide = unionHide(t.hide, hs)
		kept = append(kept, t)
	}
	return kept
}

func (x *ppExpander) substBody(m *ppMacro, body []ppTok, idx map[string]int, arg func(int) []ppTok, full func(int) []ppTok, vaIndex int, lvl int) []ppTok {
	param := func(t ppTok) (int, bool) {
		if t.kind != 'i' {
			return 0, false
		}
		i, ok := idx[t.text]
		return i, ok
	}
	var out []ppTok
	for i := 0; i < len(body); i++ {
		t := body[i]
		// # 引数 → 文字列
		if m.Func && t.kind == 'p' && t.text == "#" && i+1 < len(body) {
			if pi, ok := param(body[i+1]); ok {
				out = append(out, ppTok{text: stringize(arg(pi)), kind: 's', space: t.space, lvl: lvl})
				i++
				continue
			}
		}
		// __VA_OPT__(...) は可変引数が空でなければ中身、空なら何も無し
		if vaIndex >= 0 && t.kind == 'i' && t.text == "__VA_OPT__" && i+1 < len(body) && body[i+1].text == "(" {
			end := matchingParen(body, i+1)
			if end > 0 {
				if len(full(vaIndex)) > 0 {
					inner := x.substBody(m, body[i+2:end], idx, arg, full, vaIndex, lvl)
					if len(inner) > 0 {
						inner[0].space = t.space
					}
					out = append(out, inner...)
				} else {
					out = append(out, ppTok{kind: 'm'})
				}
				i = end
				continue
			}
		}
		// GNU の `, ## __VA_ARGS__`: 可変引数が空なら前の , を消す
		if t.paste && vaIndex >= 0 && len(out) > 0 && out[len(out)-1].text == "," && i+1 < len(body) {
			if pi, ok := param(body[i+1]); ok && pi == vaIndex {
				va := cloneToks(arg(pi))
				if len(va) == 0 {
					out = out[:len(out)-1]
				} else {
					va[0].space = body[i+1].space
					out = append(out, va...)
				}
				i++
				continue
			}
		}
		if pi, ok := param(t); ok {
			var rep []ppTok
			if (i > 0 && body[i-1].paste) || (i+1 < len(body) && body[i+1].paste) {
				rep = cloneToks(arg(pi)) // ## の隣は展開しないで入れる
			} else {
				rep = full(pi)
			}
			if len(rep) == 0 {
				rep = []ppTok{{kind: 'm'}}
			}
			rep[0].space = t.space
			out = append(out, rep...)
			continue
		}
		t.lvl = lvl
		out = append(out, t)
	}
	return out
}

func matchingParen(ts []ppTok, open int) int {
	depth := 0
	for i := open; i < len(ts); i++ {
		switch ts[i].text {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// glue は ## の左右をつなぐ。片方が空（プレースマーカー）ならもう片方。つないでも 1 つの
// 字句にならないときは（コンパイラは誤りにする）、つながずに 2 つのまま残す。
func glue(l, r ppTok) []ppTok {
	switch {
	case l.kind == 'm':
		r.space = l.space
		return []ppTok{r}
	case r.kind == 'm':
		return []ppTok{l}
	}
	ts := lexPP(l.text + r.text)
	if len(ts) != 1 {
		return []ppTok{l, r}
	}
	t := ts[0]
	t.space = l.space
	t.hide = l.hide
	t.lvl = max(l.lvl, r.lvl)
	return []ppTok{t}
}

func unionHide(a, b map[string]bool) map[string]bool {
	if len(b) == 0 {
		return a
	}
	out := make(map[string]bool, len(a)+len(b))
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// stringize は # の引数を文字列にする。字句の間の空白は 1 つに、文字列と文字の中の " と \ は
// 逃がす（規格どおり）。
func stringize(ts []ppTok) string {
	var b strings.Builder
	b.WriteByte('"')
	for i, t := range ts {
		if t.kind == 'm' {
			continue
		}
		if i > 0 && t.space {
			b.WriteByte(' ')
		}
		if t.kind == 's' {
			b.WriteString(strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(t.text))
			continue
		}
		b.WriteString(t.text)
	}
	b.WriteByte('"')
	return b.String()
}
