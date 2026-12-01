package engine

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 呼び出しの行が、関数の中でどんな条件のときに実行されるか（`[case ST_IDLE] [if !err]`）。
// #if（ビルドの設定）とは別の、実行のときの分岐。呼び出し元の一覧で「いつ呼ばれるか」が
// 読めると、状態や戻り値による分岐を本体を開かずに絞れる。
//
// 関数の始まりから行まで、コメントと文字列を落としたコードを1回だけ前向きに読み、
// ブレースの入れ子と、それを開いた制御文（if / else / while / for / switch / do）を積む。
// switch の中では最後に読んだ case のラベルを持つ。波括弧の無い `if (x) foo();` と、
// 前にある `if (x) return ...;`（その後の行は !(x) のときだけ実行される）も見る。

type guardFrame struct {
	kind  string // if / else / loop / switch / block
	cond  string
	label string   // switch の中で、いま読んでいる case
	early []string // この塊の中で、前にあった `if (c) return;` の !(c)
	// pre は、波括弧の無い制御文の本体がこの塊であること（`for (...) if (a) {` の for）
	pre []guardFrame
	// elseOf は `else if` の鎖で、前の if の条件（外側から）。`if (a) ... else if (b) {` の
	// 中は a が偽のときだけ実行される
	elseOf []string
	// exits は、この塊の中で最後に読んだ文が return / goto など、後ろへ続かない文であること。
	// `if (c) { ...; return; }` を閉じたとき、その後ろの行は !(c) のときだけ実行される
	exits bool
}

// guardCondMax は条件 1 つの長さの目安。超えたら呼び出しの引数を中から ... にして縮める
// （後ろの比較 `== NULL` は落とさない。落とすと意味が逆に読める）
const guardCondMax = 60

var (
	reGuardIf     = regexp.MustCompile(`^(?:else\s+)?if\s*\(`)
	reGuardLoop   = regexp.MustCompile(`^(?:while|for)\s*\(`)
	reGuardSwitch = regexp.MustCompile(`^switch\s*\(`)
	// 文字のラベル（case 'x':）は、文字列を落としたコードでは case : になる
	reGuardCase  = regexp.MustCompile(`^(case\b[^:]*|default)\s*:`)
	reGuardLabel = regexp.MustCompile(`^([A-Za-z_]\w*)\s*:([^:]|$)`)
	// 戻らない呼び出し（エラーで抜ける、止める）も return と同じく、その後の行には来ない
	reGuardExit = regexp.MustCompile(`^\{?\s*(?:return\b|goto\b|break\s*;|continue\s*;|` +
		`(?:elog|ereport)\s*\(\s*(?:ERROR|FATAL|PANIC)\b|BUG\s*\(\s*\)|panic\s*\(|abort\s*\(\s*\)|` +
		`_?exit\s*\(|__builtin_unreachable\s*\()`)
	// 繰り返しを書くマクロ（`list_for_each_entry(pos, head, member) {`、`foreach(lc, list)`）
	reGuardMacroCall = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\(`)
)

// macroLoopHead は rest の先頭が、名前に for_each / foreach を含む呼び出しで、その後ろに
// { か文が続く（繰り返しの本体を持つ）とき、閉じ括弧の位置を返す。後ろが ; なら普通の
// 呼び出しなので -1。後ろが読めない（聞かれた行の手前で終わる）ときは、聞かれた行が本体。
func macroLoopHead(rest string) int {
	m := reGuardMacroCall.FindStringSubmatch(rest)
	if m == nil {
		return -1
	}
	low := strings.ToLower(m[1])
	if !strings.Contains(low, "for_each") && !strings.Contains(low, "foreach") {
		return -1
	}
	depth := 0
	for j := len(m[0]) - 1; j < len(rest); j++ {
		switch rest[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				after := strings.TrimLeft(rest[j+1:], " \t\r\n")
				if after == "" || after[0] == '{' || after[0] == '(' || after[0] == '*' || isIdentByte(after[0]) {
					return j
				}
				return -1
			}
		}
	}
	return -1
}

// shortCond は条件の空白を詰める。長さはここでは縮めない（否定を付けてから、
// 見せる直前に condClip で縮める）。
func shortCond(c string) string {
	return strings.Join(strings.Fields(c), " ")
}

// guardsIn は code（コメントと文字列を落とした行列）の、start 行から始まる関数の中の
// line 行を囲む実行時の条件を、外側から返す。
func guardsIn(code []string, start, line int) []string {
	return guardsBefore(code, start, line, "")
}

// guardsBefore は guardsIn と同じだが、line 行の頭の prefix（その行の、聞きたい文より前の
// 部分）も読む。`if (!p) return -ENOMEM;` の return のように、条件と文が 1 行にあるとき。
func guardsBefore(code []string, start, line int, prefix string) []string {
	return finishGuards(guardsRaw(code, start, line, prefix), nil)
}

// guardsRaw は条件を縮めず、リテラルの印も戻さずに返す。
func guardsRaw(code []string, start, line int, prefix string) []string {
	if start < 1 || line <= start || line > len(code) {
		return nil
	}
	// 関数の本体の始まり（最初の {）まで飛ばす。#if などの行は文ではないので読まない
	var text strings.Builder
	opened, cont := false, false
	for i := start; i < line; i++ {
		l := code[i-1]
		if t := strings.TrimSpace(l); cont || strings.HasPrefix(t, "#") {
			cont = strings.HasSuffix(t, "\\")
			text.WriteByte('\n')
			continue
		}
		if !opened {
			j := strings.Index(l, "{")
			if j < 0 {
				continue
			}
			opened = true
			l = l[j+1:]
		}
		text.WriteString(l)
		text.WriteByte('\n')
	}
	if !opened {
		return nil
	}
	// 聞かれた行の、聞きたい文より前の部分（`if (err) goto out;` の `if (err)`）も読む
	text.WriteString(prefix)
	s := text.String()
	stack := []guardFrame{{kind: "block"}}
	var pend *guardFrame     // 制御文の見出しを読んだが、まだ { か文が来ていない
	var singles []guardFrame // 波括弧の無い本体を読んでいる最中の見出し（外側から）
	var lastIf []string      // 直前に閉じた if の鎖の条件（else が来たときのため）
	chainOf := func(f guardFrame) []string {
		return append(append([]string(nil), f.elseOf...), f.cond)
	}
	innerIf := func() []string { // 波括弧の無い入れ子のうち、いちばん内側の if
		for k := len(singles) - 1; k >= 0; k-- {
			if singles[k].kind == "if" {
				return chainOf(singles[k])
			}
		}
		return nil
	}
	// 本体を待っている見出しの後ろに別の制御文が来たら、その見出しの本体はこの文
	takePend := func() {
		if pend != nil {
			singles = append(singles, *pend)
			pend = nil
		}
	}
	stmtStart := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		if stmtStart {
			rest := s[i:]
			top := &stack[len(stack)-1]
			// 塊の中の最後の文が抜ける文か。閉じる } と空の文は文として数えない
			if c != '}' && c != ';' {
				top.exits = pend == nil && len(singles) == 0 && reGuardExit.MatchString(rest) && !strings.HasPrefix(rest, "{")
			}
			switch {
			case reGuardCase.MatchString(rest) && top.kind == "switch":
				m := reGuardCase.FindStringSubmatch(rest)
				top.label = strings.Join(strings.Fields(m[1]), " ")
				if top.label == "case" {
					top.label = "case (char)"
				}
				// 前の case の中の `if (e) return;` は、この case には掛からない
				top.early, singles, pend = nil, nil, nil
				i += len(m[0]) - 1
				continue
			case reGuardLabel.MatchString(rest) && !(strings.HasPrefix(rest, "default") && (len(rest) == 7 || !isIdentByte(rest[7]))):
				// goto の行き先。前の `if (c) goto out;` の後でも、ここには両方の道から来る
				m := reGuardLabel.FindStringSubmatch(rest)
				top.early = nil
				// 名前の最後の文字まで進め、そこから : を探す（名前の直後が : の `out:` でも、
				// その次の : まで読み飛ばさない）
				i += len(m[1]) - 1
				for i+1 < len(s) && s[i+1] != ':' {
					i++
				}
				i++
				continue
			case macroLoopHead(rest) >= 0:
				takePend()
				j := macroLoopHead(rest)
				pend = &guardFrame{kind: "loop", cond: shortCond(rest[:j+1])}
				i += j
				continue
			case reGuardIf.MatchString(rest), reGuardLoop.MatchString(rest), reGuardSwitch.MatchString(rest):
				kind := "if"
				if reGuardLoop.MatchString(rest) {
					kind = "loop"
				} else if reGuardSwitch.MatchString(rest) {
					kind = "switch"
				}
				takePend()
				open := strings.Index(rest, "(")
				depth, j := 0, open
				for ; j < len(rest); j++ {
					if rest[j] == '(' {
						depth++
					} else if rest[j] == ')' {
						depth--
						if depth == 0 {
							break
						}
					}
				}
				if j >= len(rest) {
					return frameGuards(stack, singles)
				}
				pend = &guardFrame{kind: kind, cond: shortCond(rest[open+1 : j])}
				if kind == "if" && strings.HasPrefix(rest, "else") {
					pend.elseOf = lastIf
				}
				i += j
				stmtStart = true
				// 波括弧が無く、本体が return/goto なら早い抜け
				after := strings.TrimLeft(rest[j+1:], " \t\r\n")
				if kind == "if" && reGuardExit.MatchString(after) && !strings.HasPrefix(after, "{") {
					semi := strings.Index(after, ";")
					if semi >= 0 && i+1+(len(rest[j+1:])-len(after))+semi < len(s) {
						// 波括弧の無い別の制御文の本体の中（`for (...) if (x) continue;`）なら、
						// 抜けるのはその文だけで、後ろの行には掛からない
						// `else if (e) return;` も、if の側を通ったときは抜けないので数えない
						if len(singles) == 0 && !strings.HasPrefix(rest, "else") {
							top.early = append(top.early, negate(pend.cond))
						}
						i += (len(rest[j+1:]) - len(after)) + semi + 1
						pend, singles, lastIf = nil, nil, nil
					}
				}
				continue
			case strings.HasPrefix(rest, "else") && (len(rest) == 4 || !isIdentByte(rest[4])):
				if !reGuardIf.MatchString(rest) {
					pend = &guardFrame{kind: "else"}
					if n := len(lastIf); n > 0 {
						pend.cond, pend.elseOf = lastIf[n-1], lastIf[:n-1]
					}
					i += 3
					continue
				}
			case strings.HasPrefix(rest, "do") && (len(rest) == 2 || !isIdentByte(rest[2])):
				takePend()
				pend = &guardFrame{kind: "loop", cond: "do"}
				i++
				continue
			}
		}
		stmtStart = false
		switch c {
		case '{':
			f := guardFrame{kind: "block"}
			if pend != nil {
				f.kind, f.cond, f.elseOf = pend.kind, pend.cond, pend.elseOf
				pend = nil
			}
			f.pre, singles = singles, nil
			stack = append(stack, f)
			stmtStart = true
		case '}':
			if len(stack) > 1 {
				f := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				lastIf = nil
				if f.kind == "if" {
					lastIf = chainOf(f)
					// `if (c) { ...; return; }` の後ろは !(c) のときだけ。else if の鎖の中と、
					// 波括弧の無い制御文の本体（`for (...) if (c) { break; }`）は外す
					// else が続くなら、その中にも !(c) が重ねて出るので付けない
					next := strings.TrimLeft(s[i+1:], " \t\r\n")
					elseNext := strings.HasPrefix(next, "else") && (len(next) == 4 || !isIdentByte(next[4]))
					if f.exits && len(f.elseOf) == 0 && len(f.pre) == 0 && !elseNext {
						top := &stack[len(stack)-1]
						top.early = append(top.early, negate(f.cond))
					}
				}
			}
			stmtStart = true
			pend, singles = nil, nil
		case ';':
			lastIf = innerIf()
			// 本体の無い見出し（`while (busy()) ;`、do-while の後ろの `while (c);`）も、ここで終わる
			pend = nil
			if next := strings.TrimLeft(s[i+1:], " \t\r\n"); strings.HasPrefix(next, "else") && (len(next) == 4 || !isIdentByte(next[4])) {
				// `if (a) if (b) y(); else x();` の else は内側の if のもの。外側の見出しは続く
				k := len(singles) - 1
				for k >= 0 && singles[k].kind != "if" {
					k--
				}
				if k >= 0 {
					singles = singles[:k]
				} else {
					singles = nil
				}
			} else {
				singles = nil
			}
			stmtStart = true
		default:
			takePend() // 波括弧の無い本体が始まった
		}
	}
	// 行に着いた時点で、本体を待っている見出しも、読みかけの1文の見出しも、その行に掛かる
	if pend != nil {
		singles = append(singles, *pend)
	}
	return frameGuards(stack, singles)
}

func isIdentByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// frameGuards は積んだ塊と、波括弧の無い本体を読んでいる見出しを、外側からの条件の文字列にする。
func frameGuards(stack []guardFrame, extra []guardFrame) []string {
	var out []string
	early := map[string]bool{}
	var add func(f guardFrame)
	add = func(f guardFrame) {
		for _, p := range f.pre {
			add(p)
		}
		// 塊の条件が先、その塊の中の早い抜けが後（外側から）。同じ条件の早い抜けが何度も
		// 続く（`if (retval) goto out;` を繰り返す）ときは 1 つにする
		defer func() {
			for _, c := range f.early {
				if !early[c] {
					early[c] = true
					out = append(out, c)
				}
			}
		}()
		for _, c := range f.elseOf {
			out = append(out, "else of "+c)
		}
		switch f.kind {
		case "if":
			out = append(out, "if "+f.cond)
		case "else":
			if f.cond != "" {
				out = append(out, "else of "+f.cond)
			} else {
				out = append(out, "else")
			}
		case "loop":
			if f.cond == "do" {
				out = append(out, "in do-while")
			} else {
				out = append(out, "in loop")
			}
		case "switch":
			if f.label != "" {
				out = append(out, f.label)
			}
		}
	}
	for _, f := range stack {
		add(f)
	}
	for _, f := range extra {
		add(f)
	}
	return out
}

// guardCache は（ファイル）→ コメントと文字列を落とした行と関数の範囲。1 回の問い合わせの
// 中で、同じファイルの行を何度も引くので使い回す。
type guardCache struct {
	mu    sync.Mutex
	files map[string]*guardFile
}

type guardFile struct {
	code []string
	lits []string // code の中のリテラルの印が指す、元の綴り
	frs  []search.FuncRange
}

func (g *guardCache) at(absFile string, line int) []string {
	return g.before(absFile, line, "")
}

// atWord は line 行の、語 word が最初に出る所より前も読んで、条件を返す
// （`if (err) goto out;` の goto、`if (!ok) elog(ERROR, ...)` の elog）。
func (g *guardCache) atWord(absFile string, line int, word string) []string {
	f := g.file(absFile)
	prefix := ""
	if line >= 1 && line <= len(f.code) {
		if i := wordIndex(f.code[line-1], word); i > 0 {
			prefix = f.code[line-1][:i]
		}
	}
	return g.before(absFile, line, prefix)
}

// wordIndex は s の中で語 w が（名前の一部ではなく）最初に出る位置。無ければ -1。
func wordIndex(s, w string) int {
	for from := 0; ; {
		i := strings.Index(s[from:], w)
		if i < 0 {
			return -1
		}
		i += from
		j := i + len(w)
		if (i == 0 || !isIdentByte(s[i-1])) && (j == len(s) || !isIdentByte(s[j])) {
			return i
		}
		from = i + 1
	}
}

func (g *guardCache) file(absFile string) *guardFile {
	g.mu.Lock()
	if g.files == nil {
		g.files = map[string]*guardFile{}
	}
	f, ok := g.files[absFile]
	if !ok {
		f = &guardFile{}
		if lines, err := search.CachedLines(absFile); err == nil {
			f.code, f.lits = search.CodeLinesLits(lines)
			f.frs = search.CachedFunctionRanges(absFile)
		}
		g.files[absFile] = f
	}
	g.mu.Unlock()
	return f
}

func (g *guardCache) before(absFile string, line int, prefix string) []string {
	f := g.file(absFile)
	start := 0
	for _, fr := range f.frs {
		if fr.Start <= line && line <= fr.End {
			start = fr.Start
		}
	}
	if start == 0 {
		return nil
	}
	return finishGuards(guardsRaw(f.code, start, line, prefix), f.lits)
}

// finishGuards は条件を見せる形にする。リテラルの印を元の綴り（長ければ縮めて）に戻し、
// 長い条件は condClip で縮める。
func finishGuards(conds []string, lits []string) []string {
	for i, c := range conds {
		conds[i] = condClip(restoreLits(c, lits), guardCondMax)
	}
	return conds
}

// guardLitMax はリテラル 1 つを見せる長さの目安（引用符を除く）。超えたら頭だけ残す
const guardLitMax = 16

// restoreLits は印（\x01 番号 \x02）を元のリテラルに戻す。表に無い番号（lits を
// 持たずに読んだとき）は "..." にする。
func restoreLits(c string, lits []string) string {
	if !strings.ContainsRune(c, search.LitMark) {
		return c
	}
	var b strings.Builder
	for i := 0; i < len(c); i++ {
		if c[i] != search.LitMark {
			b.WriteByte(c[i])
			continue
		}
		j := strings.IndexByte(c[i:], search.LitEnd)
		if j < 0 {
			break
		}
		n, err := strconv.Atoi(c[i+1 : i+j])
		if err != nil || n < 0 || n >= len(lits) {
			b.WriteString(`"..."`)
		} else {
			b.WriteString(shortLit(lits[n]))
		}
		i += j
	}
	return b.String()
}

// shortLit は長いリテラルを、頭と ... に縮める（`"could not ope..."`）。
func shortLit(lit string) string {
	if len(lit) < 2 {
		return lit
	}
	q := lit[0]
	body := lit[1:]
	if strings.HasSuffix(body, string(q)) {
		body = body[:len(body)-1]
	}
	if len(body) <= guardLitMax {
		return lit
	}
	cut := guardLitMax - 3
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	head := body[:cut]
	// エスケープの途中で切らない
	if n := len(head) - len(strings.TrimRight(head, "\\")); n%2 == 1 {
		head = head[:len(head)-1]
	}
	return string(q) + head + "..." + string(q)
}

// condClip は長い条件を縮める。呼び出しの引数を、長いものから `f(...)` にしていき、
// それでも長ければ真ん中を ... にして頭と尻を残す。尻を残すのは、`(fp = open(x)) == NULL`
// の `== NULL` を切ると、条件の意味が逆に読めるため。文字列の中の括弧は数えない。
func condClip(c string, max int) string {
	for len(c) > max {
		bestOpen, bestClose := -1, -1
		var stack []int
		inQ := byte(0)
		for i := 0; i < len(c); i++ {
			ch := c[i]
			if inQ != 0 {
				if ch == '\\' {
					i++
				} else if ch == inQ {
					inQ = 0
				}
				continue
			}
			switch ch {
			case '"', '\'':
				inQ = ch
			case '(':
				stack = append(stack, i)
			case ')':
				if len(stack) == 0 {
					continue
				}
				o := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				// 呼び出しの引数（名前の直後の括弧）だけ。中身が既に ... なら縮めない
				k := o - 1
				for k >= 0 && c[k] == ' ' {
					k--
				}
				if k < 0 || !isIdentByte(c[k]) || c[o+1:i] == "..." {
					continue
				}
				if i-o > bestClose-bestOpen {
					bestOpen, bestClose = o, i
				}
			}
		}
		if bestOpen < 0 || bestClose-bestOpen-1 <= 3 {
			break
		}
		c = c[:bestOpen+1] + "..." + c[bestClose:]
	}
	if len(c) <= max {
		return c
	}
	// 真ん中を落とす。頭を多めに、尻（比較の相手）も残す
	tail := max / 3
	head := max - tail - 5
	for head > 0 && !utf8.RuneStart(c[head]) {
		head--
	}
	t := len(c) - tail
	for t < len(c) && !utf8.RuneStart(c[t]) {
		t++
	}
	return strings.TrimRight(c[:head], " ") + " ... " + strings.TrimLeft(c[t:], " ")
}

// negate は条件の否定を短く書く。`!x` の否定は `x`、`!(a && b)` は `a && b`、
// ほかは `!(cond)`（全体を括弧で包む）。
func negate(c string) string {
	if strings.HasPrefix(c, "!") && !strings.HasPrefix(c, "!=") {
		rest := strings.TrimSpace(c[1:])
		if topLevelSimple(rest) {
			return strings.TrimSpace(unwrapParens(rest))
		}
	}
	return "!(" + c + ")"
}

// topLevelSimple は、括弧の外に && || ?: 比較 などの2項演算が無い（1つの項）か。
func topLevelSimple(c string) bool {
	depth := 0
	for i := 0; i < len(c); i++ {
		switch c[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case '&', '|', '?', '<', '>', '=', '+', '*', '/', '%', '^':
			if depth == 0 {
				return false
			}
		case '-':
			if i+1 < len(c) && c[i+1] == '>' {
				i++ // メンバーの -> は演算子ではない
				continue
			}
			if depth == 0 {
				return false
			}
		}
	}
	return true
}

// unwrapParens は全体を包む括弧を1組外す（`(a && b)` → `a && b`）。
func unwrapParens(c string) string {
	if !strings.HasPrefix(c, "(") || !strings.HasSuffix(c, ")") {
		return c
	}
	depth := 0
	for i := 0; i < len(c); i++ {
		switch c[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(c)-1 {
				return c // 最初の ( が最後の ) と対でない（(a) && (b)）
			}
		}
	}
	return c[1 : len(c)-1]
}
