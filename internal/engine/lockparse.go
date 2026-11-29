package engine

import (
	"sort"
	"strings"
)

// ---- ロックを追うための、関数の本体の文の読み取り ----

// 関数の本体（コメントと文字列を落としたコード）を、ロックを追うのに要るだけの文の木にする。
// guards.go は 1 行の上にある条件だけを見ればよいので前向きに 1 回読むが、ロックは道ごとに
// 持ち方が変わる（if の片方でだけ放す、goto で後ろのラベルへ飛ぶ）ので、文を木にしてから
// 道ごとに追う。式の中身は読まず、呼び出しの名前と引数だけを拾う。
//
// #if / #ifdef は最初の枝だけを読む（#elif / #else の中は捨てる）。両方の枝で同じロックを
// 取っていると、2 回取ったことになるため。ビルドの設定によって変わる道は見えない。

// lkSrc は本体のテキストと、位置から行への対応。
type lkSrc struct {
	s      string
	starts []int // 行の始まりの位置
	first  int   // starts[0] の行番号
}

func (x *lkSrc) line(pos int) int {
	i := sort.Search(len(x.starts), func(i int) bool { return x.starts[i] > pos }) - 1
	if i < 0 {
		i = 0
	}
	return x.first + i
}

// lockSource は code の start〜end 行（関数の範囲）から、#elif / #else の枝と #define の
// 行を空にしたテキストを作る。行の数と位置は元のまま。
func lockSource(code []string, start, end int) *lkSrc {
	if start < 1 {
		start = 1
	}
	if end > len(code) {
		end = len(code)
	}
	src := &lkSrc{first: start}
	var b strings.Builder
	type ppFrame struct{ skip bool }
	var pp []ppFrame
	skipping := func() bool {
		for _, f := range pp {
			if f.skip {
				return true
			}
		}
		return false
	}
	cont := false
	for i := start; i <= end; i++ {
		src.starts = append(src.starts, b.Len())
		l := code[i-1]
		t := strings.TrimSpace(l)
		if cont {
			cont = strings.HasSuffix(t, "\\")
			b.WriteByte('\n')
			continue
		}
		if strings.HasPrefix(t, "#") {
			cont = strings.HasSuffix(t, "\\")
			d := strings.TrimSpace(strings.TrimPrefix(t, "#"))
			switch {
			case strings.HasPrefix(d, "if"):
				pp = append(pp, ppFrame{})
			case strings.HasPrefix(d, "el"):
				if len(pp) > 0 {
					pp[len(pp)-1].skip = true
				}
			case strings.HasPrefix(d, "endif"):
				if len(pp) > 0 {
					pp = pp[:len(pp)-1]
				}
			}
			b.WriteByte('\n')
			continue
		}
		if !skipping() {
			b.WriteString(l)
		}
		b.WriteByte('\n')
	}
	src.s = b.String()
	return src
}

// lkExpr は本体の中の式（位置付き）。
type lkExpr struct {
	pos  int
	text string
}

// lkStmt は文の木の1つ。
type lkStmt struct {
	kind       string // block / expr / if / while / for / do / switch / case / label / goto / return / break / continue / loop / empty
	pos        int
	expr       lkExpr // expr と return の式、if / while / do / switch の条件、loop の見出し
	init, step lkExpr // for の初期化と後処理
	body       []*lkStmt
	then, els  *lkStmt
	name       string // label と goto の名前
	// guard は scoped_guard(TYPE, &lock) { ... } の TYPE と、ロックを指す引数
	guardType, guardArg string
}

type lkParser struct {
	s string
}

func (p *lkParser) skipWS(i int) int {
	for i < len(p.s) && (p.s[i] == ' ' || p.s[i] == '\t' || p.s[i] == '\n' || p.s[i] == '\r' || p.s[i] == '\f' || p.s[i] == '\v') {
		i++
	}
	return i
}

func (p *lkParser) word(i int) string {
	j := i
	for j < len(p.s) && isIdentByte(p.s[j]) {
		j++
	}
	if j > i && p.s[i] >= '0' && p.s[i] <= '9' {
		return ""
	}
	return p.s[i:j]
}

// matchParen は p.s[i] の開き括弧に対応する閉じ括弧の位置（無ければ -1）。
func (p *lkParser) matchParen(i int) int {
	depth := 0
	for j := i; j < len(p.s); j++ {
		switch p.s[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

// stmtEnd は i から始まる式の文の終わり（深さ 0 の ;）を返す。閉じていない } に着いたら
// そこで止める（; の無い文）。第2戻り値は ; で終わったか。
func (p *lkParser) stmtEnd(i int) (int, bool) {
	depth := 0
	for j := i; j < len(p.s); j++ {
		switch p.s[j] {
		case '(', '[', '{':
			depth++
		case ')', ']':
			if depth > 0 {
				depth--
			}
		case '}':
			if depth == 0 {
				return j, false
			}
			depth--
		case ';':
			if depth == 0 {
				return j, true
			}
		}
	}
	return len(p.s), false
}

// parseBlock は { の後ろ（i）から、対の } までの文を読む。戻り値の位置は } の後ろ。
func (p *lkParser) parseBlock(i int) ([]*lkStmt, int) {
	var out []*lkStmt
	for {
		i = p.skipWS(i)
		if i >= len(p.s) {
			return out, i
		}
		if p.s[i] == '}' {
			return out, i + 1
		}
		st, n := p.parseStmt(i)
		if n <= i {
			n = i + 1
		}
		if st != nil {
			out = append(out, st)
		}
		i = n
	}
}

// parenHead は i（キーワードの後ろ）にある ( 条件 ) を読む。
func (p *lkParser) parenHead(i int) (lkExpr, int, bool) {
	j := p.skipWS(i)
	if j >= len(p.s) || p.s[j] != '(' {
		return lkExpr{}, i, false
	}
	k := p.matchParen(j)
	if k < 0 {
		return lkExpr{}, i, false
	}
	return lkExpr{pos: j + 1, text: p.s[j+1 : k]}, k + 1, true
}

func (p *lkParser) exprStmt(kind string, i, from int) (*lkStmt, int) {
	end, semi := p.stmtEnd(from)
	st := &lkStmt{kind: kind, pos: i, expr: lkExpr{pos: from, text: p.s[from:end]}}
	if semi {
		end++
	}
	return st, end
}

func (p *lkParser) parseStmt(i int) (*lkStmt, int) {
	i = p.skipWS(i)
	if i >= len(p.s) {
		return nil, i
	}
	switch p.s[i] {
	case '{':
		body, n := p.parseBlock(i + 1)
		return &lkStmt{kind: "block", pos: i, body: body}, n
	case ';':
		return &lkStmt{kind: "empty", pos: i}, i + 1
	case '}':
		return nil, i
	}
	w := p.word(i)
	after := i + len(w)
	switch w {
	case "if":
		cond, n, ok := p.parenHead(after)
		if !ok {
			break
		}
		st := &lkStmt{kind: "if", pos: i, expr: cond}
		st.then, n = p.parseStmt(n)
		if m := p.skipWS(n); p.word(m) == "else" {
			st.els, n = p.parseStmt(m + 4)
		}
		return st, n
	case "while", "switch":
		cond, n, ok := p.parenHead(after)
		if !ok {
			break
		}
		st := &lkStmt{kind: w, pos: i, expr: cond}
		st.then, n = p.parseStmt(n)
		return st, n
	case "for":
		head, n, ok := p.parenHead(after)
		if !ok {
			break
		}
		st := &lkStmt{kind: "for", pos: i}
		parts := splitTopLevel(head.text, ';')
		off := head.pos
		for k, part := range parts {
			e := lkExpr{pos: off, text: part}
			switch k {
			case 0:
				st.init = e
			case 1:
				st.expr = e
			case 2:
				st.step = e
			}
			off += len(part) + 1
		}
		st.then, n = p.parseStmt(n)
		return st, n
	case "do":
		st := &lkStmt{kind: "do", pos: i}
		var n int
		st.then, n = p.parseStmt(after)
		if m := p.skipWS(n); p.word(m) == "while" {
			if cond, k, ok := p.parenHead(m + 5); ok {
				st.expr = cond
				n = k
				if k2 := p.skipWS(k); k2 < len(p.s) && p.s[k2] == ';' {
					n = k2 + 1
				}
			}
		}
		return st, n
	case "case", "default":
		if w == "default" {
			if m := p.skipWS(after); m >= len(p.s) || p.s[m] != ':' {
				break
			}
		}
		j := strings.IndexByte(p.s[i:], ':')
		if j < 0 {
			break
		}
		return &lkStmt{kind: "case", pos: i}, i + j + 1
	case "return":
		return p.exprStmt("return", i, after)
	case "goto":
		end, semi := p.stmtEnd(after)
		st := &lkStmt{kind: "goto", pos: i, name: strings.TrimSpace(p.s[after:end])}
		if semi {
			end++
		}
		return st, end
	case "break", "continue":
		end, semi := p.stmtEnd(after)
		if semi {
			end++
		}
		return &lkStmt{kind: w, pos: i}, end
	case "else":
		// #if で片方の枝を捨てた後の、対の無い else
		return &lkStmt{kind: "empty", pos: i}, after
	case "":
		return p.exprStmt("expr", i, i)
	}
	m := p.skipWS(after)
	if w != "" && m < len(p.s) && p.s[m] == ':' && (m+1 >= len(p.s) || p.s[m+1] != ':') {
		return &lkStmt{kind: "label", pos: i, name: w}, m + 1
	}
	// 本体を持つマクロ（list_for_each_entry(...) {、scoped_guard(spinlock, &l) {）
	if w != "" && m < len(p.s) && p.s[m] == '(' {
		if k := p.matchParen(m); k > 0 {
			n := p.skipWS(k + 1)
			loop := strings.Contains(strings.ToLower(w), "for_each") || strings.Contains(strings.ToLower(w), "foreach")
			body := n < len(p.s) && (p.s[n] == '{' || loop && (isIdentByte(p.s[n]) || p.s[n] == '(' || p.s[n] == '*'))
			if body {
				st := &lkStmt{kind: "loop", pos: i, expr: lkExpr{pos: m + 1, text: p.s[m+1 : k]}}
				if !loop {
					st.kind = "mblock"
					if w == "scoped_guard" {
						args := splitTopLevel(st.expr.text, ',')
						if len(args) >= 1 {
							st.guardType = strings.TrimSpace(args[0])
						}
						if len(args) >= 2 {
							st.guardArg = args[1]
						}
					}
				}
				var e int
				st.then, e = p.parseStmt(n)
				return st, e
			}
		}
	}
	return p.exprStmt("expr", i, i)
}

// splitTopLevel は s を括弧の外の sep で分ける。
func splitTopLevel(s string, sep byte) []string {
	var out []string
	depth, from := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		default:
			if s[i] == sep && depth == 0 {
				out = append(out, s[from:i])
				from = i + 1
			}
		}
	}
	return append(out, s[from:])
}

// lkCall は式の中の呼び出し1つ。
type lkCall struct {
	name        string
	pos         int // 名前の位置（式の中）
	open, close int // 括弧の位置（式の中）
	args        []string
}

var lkNotCalls = map[string]bool{
	"if": true, "while": true, "for": true, "switch": true, "return": true, "sizeof": true,
	"typeof": true, "__typeof__": true, "__typeof": true, "_Alignof": true, "alignof": true,
	"__alignof__": true, "defined": true, "likely": true, "unlikely": true, "__builtin_expect": true,
	"offsetof": true, "_Generic": true, "__attribute__": true, "__extension__": true,
}

// exprCalls は式の中の呼び出しを、引数を先に評価する順（閉じ括弧の順）で返す。
func exprCalls(s string) []lkCall {
	var out []lkCall
	for i := 0; i < len(s); i++ {
		if !isIdentByte(s[i]) || (i > 0 && isIdentByte(s[i-1])) {
			continue
		}
		j := i
		for j < len(s) && isIdentByte(s[j]) {
			j++
		}
		name := s[i:j]
		k := j
		for k < len(s) && (s[k] == ' ' || s[k] == '\t' || s[k] == '\n' || s[k] == '\r') {
			k++
		}
		if k >= len(s) || s[k] != '(' || lkNotCalls[name] || (name[0] >= '0' && name[0] <= '9') {
			i = j - 1
			continue
		}
		depth, c := 0, -1
		for m := k; m < len(s); m++ {
			if s[m] == '(' {
				depth++
			} else if s[m] == ')' {
				depth--
				if depth == 0 {
					c = m
					break
				}
			}
		}
		if c < 0 {
			i = j - 1
			continue
		}
		var args []string
		if inner := strings.TrimSpace(s[k+1 : c]); inner != "" {
			args = splitTopLevel(s[k+1:c], ',')
		}
		out = append(out, lkCall{name: name, pos: i, open: k, close: c, args: args})
		i = j - 1
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].close < out[b].close })
	return out
}
