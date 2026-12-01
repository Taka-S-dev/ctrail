package search

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// enum の本体を読み、メンバーごとに名前・式・値・#if の条件・コメントを返す。
// ログの state=7 を名前に戻すには、明示の値だけでなく暗黙の数え上げ、別の
// メンバーやマクロを使った式、本体の中の #if まで追う必要がある。値の方針は
// マクロの値と同じ「間違った値を見せるくらいなら出さない」: #if の枝で数が
// 変わるところから先、計算できない式から先は、次に値が書かれるまで値を空にする。

// EnumMember は enum のメンバー1つ。
type EnumMember struct {
	Name string
	Expr string // = の右辺（無ければ空）
	Line int    // 1 始まり
	// Value は Known のときだけ意味を持つ
	Value int64
	Known bool
	// Why は値が決まらない理由
	Why string
	// Cond はメンバーを囲む #if の並び（外側から）。"#ifdef X"、"#else of #ifdef X" の形
	Cond []string
	// Comment はメンバーの後ろのコメント（複数行も）。無ければ直前の行のコメント
	Comment string
}

// EnumBody は enum 1つの本体。
type EnumBody struct {
	Tag     string // enum の名前（無名なら空）
	Typedef string // typedef の名前（無ければ空）
	Head    int    // enum の語がある行（1 始まり）
	Open    int    // { の行
	Close   int    // } の行
	Members []EnumMember
	events  []enumEvent
}

// enumEvent は数え上げを左右する出来事を本体の順に並べたもの。
type enumEvent struct {
	member int    // メンバーの添字。指令なら -1
	dir    string // "if" / "elif" / "else" / "endif"
	text   string // 指令の文面（"#ifdef X"）
	line   int
}

var (
	reEnumWord      = regexp.MustCompile(`\benum\b`)
	reEnumAttr      = regexp.MustCompile(`__attribute__\s*\(\(.*?\)\)`)
	reEnumMemberSeg = regexp.MustCompile(`^([A-Za-z_]\w*)\s*(?:=\s*(.+))?$`)
	reEnumDirective = regexp.MustCompile(`^#\s*(if|ifdef|ifndef|elif|else|endif)\b\s*(.*)$`)
	reIdentWord     = regexp.MustCompile(`^[A-Za-z_]\w*$`)
)

// enumCode はファイルの各行からコメントを除いたコードと、行頭でコメントの中かどうかを返す。
func enumCode(lines []string) ([]string, []bool) {
	code := make([]string, len(lines))
	inAt := make([]bool, len(lines))
	in := false
	for i, l := range lines {
		inAt[i] = in
		code[i], in = stripCommentsStateful(l, in)
	}
	return code, inAt
}

// EnumFile はファイル1つ分の、コメントを除いた行。同じファイルの enum をいくつも読む
// とき（値から名前を引くとき）に、除く作業を1回で済ませる。
type EnumFile struct {
	lines []string
	code  []string
	inAt  []bool
}

// NewEnumFile は lines から EnumFile を作る。
func NewEnumFile(lines []string) *EnumFile {
	code, inAt := enumCode(lines)
	return &EnumFile{lines: lines, code: code, inAt: inAt}
}

// EnumAt は line（1 始まり）を含む enum を読む。line は enum の語がある行、閉じの
// `} Name;` の行、メンバーの行のどれでもよい（索引はそれぞれの kind でこの3つを指す）。
func EnumAt(lines []string, line int) (EnumBody, bool) {
	return NewEnumFile(lines).At(line)
}

// At は line を含む enum を読む（EnumAt と同じ）。
func (f *EnumFile) At(line int) (EnumBody, bool) {
	lines, code, inAt := f.lines, f.code, f.inAt
	idx := line - 1
	if idx < 0 || idx >= len(lines) {
		return EnumBody{}, false
	}
	open := -1
	// enum の語のある行: { はその行か数行先（`typedef enum X` の次の行に { を書く形）
	if loc := reEnumWord.FindStringIndex(code[idx]); loc != nil {
		for i := idx; i < len(code) && i <= idx+5; i++ {
			c := code[i]
			if i == idx {
				c = c[loc[0]:]
			}
			if j := strings.IndexByte(c, '{'); j >= 0 {
				if !strings.ContainsRune(c[:j], ';') {
					open = i
				}
				break
			}
			if strings.ContainsRune(c, ';') {
				break // `enum foo;` や `enum foo x;`
			}
		}
	}
	if open < 0 {
		// メンバーの行か閉じの行: その行の最初の } より前で、閉じていない { を探す
		col := len(code[idx])
		if j := strings.IndexByte(code[idx], '}'); j >= 0 {
			col = j
		}
		if j := strings.IndexByte(code[idx][:col], '{'); j >= 0 {
			open = idx
		} else {
			open = unmatchedOpenBefore(code, idx, col)
		}
	}
	if open < 0 {
		return EnumBody{}, false
	}
	b, ok := enumHead(code, open)
	if !ok {
		return EnumBody{}, false
	}
	close := matchClose(code, open)
	if close < 0 {
		return EnumBody{}, false
	}
	b.Open, b.Close = open+1, close+1
	if b.typedefHead(code) {
		b.Typedef = typedefAfterClose(code, close)
	}
	b.parseMembers(lines, inAt)
	return b, true
}

// unmatchedOpenBefore は (idx, col) より前で、閉じていない { の行（0 始まり）を返す。
func unmatchedOpenBefore(code []string, idx, col int) int {
	depth := 0
	for i := idx; i >= 0 && i > idx-3000; i-- {
		c := code[i]
		end := len(c)
		if i == idx {
			end = col
		}
		for j := end - 1; j >= 0; j-- {
			switch c[j] {
			case '}':
				depth++
			case '{':
				depth--
				if depth < 0 {
					return i
				}
			}
		}
	}
	return -1
}

// matchClose は open 行の最初の { に対応する } の行（0 始まり）を返す。
func matchClose(code []string, open int) int {
	depth := 0
	started := false
	for i := open; i < len(code) && i < open+5000; i++ {
		for j := 0; j < len(code[i]); j++ {
			switch code[i][j] {
			case '{':
				depth++
				started = true
			case '}':
				depth--
				if started && depth == 0 {
					return i
				}
			}
		}
	}
	return -1
}

// enumHead は open 行の { の直前が enum の頭（`enum`、`enum foo`、`typedef enum foo`、
// `enum class foo : uint8_t`）か確かめ、名前と頭の行を返す。struct の中の { や
// 配列の初期化子を enum と取り違えないため、頭に enum 以外の語が混ざれば外す。
func enumHead(code []string, open int) (EnumBody, bool) {
	brace := strings.IndexByte(code[open], '{')
	// 頭は { の行と、その前の 3 行まで
	type seg struct {
		line int
		text string
	}
	var segs []seg
	for i := max(0, open-3); i < open; i++ {
		segs = append(segs, seg{i, code[i]})
	}
	segs = append(segs, seg{open, code[open][:brace]})
	headLine, rest := -1, ""
	for k := len(segs) - 1; k >= 0 && headLine < 0; k-- {
		locs := reEnumWord.FindAllStringIndex(segs[k].text, -1)
		if len(locs) == 0 {
			continue
		}
		last := locs[len(locs)-1]
		headLine = segs[k].line
		var r strings.Builder
		r.WriteString(segs[k].text[last[1]:])
		for _, s := range segs[k+1:] {
			r.WriteByte(' ')
			r.WriteString(s.text)
		}
		rest = r.String()
	}
	if headLine < 0 {
		return EnumBody{}, false
	}
	rest = reEnumAttr.ReplaceAllString(rest, " ")
	if i := strings.IndexByte(rest, ':'); i >= 0 {
		rest = rest[:i] // C++ の下敷きの型
	}
	tag := ""
	for _, w := range strings.Fields(rest) {
		if !reIdentWord.MatchString(w) {
			return EnumBody{}, false
		}
		if w != "class" && w != "struct" {
			tag = w
		}
	}
	if strings.HasPrefix(tag, "__anon") {
		tag = ""
	}
	return EnumBody{Tag: tag, Head: headLine + 1}, true
}

// typedefHead は頭の行が typedef で始まるか。
func (b *EnumBody) typedefHead(code []string) bool {
	for i := max(0, b.Head-2); i < b.Open; i++ {
		if strings.Contains(code[i], "typedef") {
			return true
		}
	}
	return false
}

// typedefAfterClose は `} Name;` の Name を返す。
func typedefAfterClose(code []string, close int) string {
	c := code[close]
	j := strings.IndexByte(c, '}')
	if j < 0 {
		return ""
	}
	s := c[j+1:]
	if close+1 < len(code) && !strings.Contains(s, ";") {
		s += " " + code[close+1]
	}
	s = reEnumAttr.ReplaceAllString(s, " ")
	ws := strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '\t' || r == ',' || r == ';' || r == '*' })
	if len(ws) > 0 && reIdentWord.MatchString(ws[0]) {
		return ws[0]
	}
	return ""
}

// parseMembers は { と } の間をメンバーに分ける。コメントを追いながら1文字ずつ読み、
// 括弧の外のカンマでメンバーを切る。行頭の # は #if の指令として条件の並びを更新する。
func (b *EnumBody) parseMembers(lines []string, inAt []bool) {
	type condFrame struct {
		open  string // 開いた指令（"#ifdef X"）
		label string // 今の枝の見出し
	}
	var conds []condFrame
	var (
		seg        strings.Builder
		segLine    = -1
		segComment string
		segDoc     string
		segCond    []string
		depth      int
		lastMember = -1
		lastEnd    = -1
		pending    string // 次のメンバーの前置きになりうるコメント
		pendEnd    = -1
		started    bool
		done       bool
	)
	curCond := func() []string {
		if len(conds) == 0 {
			return nil
		}
		out := make([]string, len(conds))
		for i, c := range conds {
			out[i] = c.label
		}
		return out
	}
	attach := func(text string, start, end int) {
		text = cleanComment(text)
		if text == "" {
			return
		}
		switch {
		case segLine >= 0:
			segComment = joinComment(segComment, text)
		case lastMember >= 0 && lastEnd == start:
			b.Members[lastMember].Comment = joinComment(b.Members[lastMember].Comment, text)
		default:
			if pendEnd >= 0 && pendEnd == start-1 {
				pending = joinComment(pending, text)
			} else {
				pending = text
			}
			pendEnd = end
		}
	}
	finish := func(endLine int) {
		text := strings.Join(strings.Fields(seg.String()), " ")
		seg.Reset()
		if text == "" {
			segLine, segComment, segDoc = -1, "", ""
			return
		}
		m := EnumMember{Line: segLine + 1, Cond: segCond}
		if sm := reEnumMemberSeg.FindStringSubmatch(text); sm != nil {
			m.Name, m.Expr = sm[1], strings.TrimSpace(sm[2])
		} else {
			m.Name = text
			m.Expr = "?"
		}
		m.Comment = segComment
		if m.Comment == "" {
			m.Comment = segDoc
		}
		b.events = append(b.events, enumEvent{member: len(b.Members), line: m.Line})
		b.Members = append(b.Members, m)
		lastMember, lastEnd = len(b.Members)-1, endLine
		segLine, segComment, segDoc = -1, "", ""
	}
	inComment := false
	var cbuf strings.Builder
	cstart := -1
	for i := b.Open - 1; i < b.Close && i < len(lines) && !done; i++ {
		l := lines[i]
		if i == b.Open-1 {
			inComment = inAt[i]
		}
		if started && !inComment {
			if t := strings.TrimSpace(l); strings.HasPrefix(t, "#") {
				// 行末の \ で続く指令は1つにまとめる
				for strings.HasSuffix(strings.TrimRight(t, " \t"), `\`) && i+1 < len(lines) {
					i++
					t = strings.TrimSuffix(strings.TrimRight(t, " \t"), `\`) + " " + strings.TrimSpace(lines[i])
				}
				code, still := stripCommentsStateful(t, false)
				inComment = still
				dm := reEnumDirective.FindStringSubmatch(strings.TrimSpace(code))
				if dm == nil {
					continue
				}
				kind, arg := dm[1], strings.Join(strings.Fields(dm[2]), " ")
				text := "#" + kind
				if arg != "" {
					text += " " + arg
				}
				switch kind {
				case "if", "ifdef", "ifndef":
					conds = append(conds, condFrame{open: text, label: text})
					kind = "if"
				case "elif":
					if n := len(conds); n > 0 {
						conds[n-1].label = text
					}
				case "else":
					if n := len(conds); n > 0 {
						conds[n-1].label = "#else of " + conds[n-1].open
					}
				case "endif":
					if n := len(conds); n > 0 {
						conds = conds[:n-1]
					}
				}
				b.events = append(b.events, enumEvent{member: -1, dir: kind, text: text, line: i + 1})
				pending, pendEnd = "", -1
				continue
			}
		}
		if started && !inComment && strings.TrimSpace(l) == "" {
			pending, pendEnd = "", -1
		}
		for j := 0; j < len(l); j++ {
			if inComment {
				k := strings.Index(l[j:], "*/")
				if k < 0 {
					cbuf.WriteString(l[j:])
					cbuf.WriteByte('\n')
					break
				}
				cbuf.WriteString(l[j : j+k])
				j += k + 1
				inComment = false
				if started {
					attach(cbuf.String(), cstart, i)
				}
				cbuf.Reset()
				continue
			}
			c := l[j]
			if c == '/' && j+1 < len(l) && l[j+1] == '*' {
				inComment, cstart = true, i
				cbuf.Reset()
				j++
				continue
			}
			if c == '/' && j+1 < len(l) && l[j+1] == '/' {
				if started {
					attach(l[j+2:], i, i)
				}
				break
			}
			if !started {
				if c == '{' {
					started = true
				}
				continue
			}
			switch {
			case c == '(':
				depth++
			case c == ')':
				depth--
			case c == ',' && depth == 0:
				finish(i)
				continue
			case c == '}' && depth == 0:
				finish(i)
				done = true
			}
			if done {
				break
			}
			if segLine < 0 && c != ' ' && c != '\t' {
				segLine = i
				segDoc, pending, pendEnd = pending, "", -1
				segCond = curCond()
			}
			if segLine >= 0 {
				seg.WriteByte(c)
			}
		}
		if inComment && cstart < 0 {
			cstart = i
		}
		if segLine >= 0 {
			seg.WriteByte(' ')
		}
	}
	if !done {
		finish(b.Close - 1)
	}
}

// cleanComment はコメントの中身から * の飾りと余白を落として1行にする。
func cleanComment(s string) string {
	var parts []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		l = strings.TrimLeft(l, "*")
		l = strings.TrimRight(l, "*")
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	return strings.Join(parts, " ")
}

func joinComment(a, b string) string {
	if a == "" {
		return b
	}
	return a + " " + b
}

// enumCount は数え上げの途中の値。
type enumCount struct {
	val   int64
	known bool
	why   string
}

// Eval はメンバーの値を本体の順に数える。resolve は本体の外の名前（マクロや別の
// enum のメンバー）を置換部の式へ引く関数、isType はキャストの型の判定（nil 可）。
// #if の枝で数が分かれるとき、閉じた後の暗黙の値は決めない（どの枝が生きているかは
// ビルドで決まる）。#if 0 の枝は数えない。
func (b *EnumBody) Eval(resolve func(string) (string, bool), isType func(string) bool) {
	type frame struct {
		start   enumCount
		ends    []enumCount
		hasElse bool
		line    int
		dead    int // 0: なし、1: 最初の枝が #if 0、2: 最初の枝だけが生きる #if 1
	}
	var stack []frame
	cur := enumCount{val: -1, known: true}
	local := map[string]enumCount{}
	for _, ev := range b.events {
		if ev.member < 0 {
			switch ev.dir {
			case "if":
				f := frame{start: cur, line: ev.line}
				switch ev.text {
				case "#if 0":
					f.dead = 1
				case "#if 1":
					f.dead = 2
				}
				stack = append(stack, f)
			case "elif", "else":
				if n := len(stack); n > 0 {
					stack[n-1].ends = append(stack[n-1].ends, cur)
					cur = stack[n-1].start
					if ev.dir == "else" {
						stack[n-1].hasElse = true
					}
				}
			case "endif":
				n := len(stack)
				if n == 0 {
					continue
				}
				f := stack[n-1]
				stack = stack[:n-1]
				f.ends = append(f.ends, cur)
				if !f.hasElse {
					f.ends = append(f.ends, f.start)
				}
				switch f.dead {
				case 1:
					f.ends = f.ends[1:]
				case 2:
					f.ends = f.ends[:1]
				}
				cur = mergeCounts(f.ends, f.line)
			}
			continue
		}
		m := &b.Members[ev.member]
		switch {
		case m.Expr == "?":
			cur = enumCount{why: "could not read this member"}
		case m.Expr != "":
			if v, ok := evalEnumExpr(m.Expr, local, resolve, isType); ok {
				cur = enumCount{val: v, known: true}
			} else {
				cur = enumCount{why: "could not compute " + m.Expr}
			}
		case cur.known:
			cur.val++
		}
		m.Value, m.Known, m.Why = cur.val, cur.known, cur.why
		if !cur.known && m.Why == "" {
			m.Why = "the value before it is unknown"
		}
		if prev, ok := local[m.Name]; ok && (prev.known != cur.known || prev.val != cur.val) {
			// 枝ごとに値の違う同じ名前: 後から参照されても値を決めない
			local[m.Name] = enumCount{why: m.Name + " has a different value in another #if branch"}
		} else {
			local[m.Name] = cur
		}
	}
}

// mergeCounts は #if の各枝の終わりの数をまとめる。全部が同じなら続きを数えられる。
func mergeCounts(ends []enumCount, line int) enumCount {
	if len(ends) == 0 {
		return enumCount{why: "the count depends on the #if at line " + strconv.Itoa(line)}
	}
	first := ends[0]
	for _, e := range ends[1:] {
		if e.known != first.known || (e.known && e.val != first.val) {
			return enumCount{why: "the count depends on the #if at line " + strconv.Itoa(line)}
		}
	}
	return first
}

var reCharLiteral = regexp.MustCompile(`'(\\(?:x[0-9a-fA-F]{1,2}|[0-7]{1,3}|[ntrabfv\\'"?])|[^'\\])'`)

// evalEnumExpr はメンバーの式を計算する。同じ enum の前のメンバーを先に引き、
// 無ければ resolve に回す。'A' のような文字の定数は数に直す。
func evalEnumExpr(expr string, local map[string]enumCount, resolve func(string) (string, bool), isType func(string) bool) (int64, bool) {
	bad := false
	expr = reCharLiteral.ReplaceAllStringFunc(expr, func(s string) string {
		v, ok := charLiteralValue(s[1 : len(s)-1])
		if !ok {
			bad = true
		}
		return strconv.FormatInt(v, 10)
	})
	if bad {
		return 0, false
	}
	st := &evalState{
		resolve: func(name string) (string, bool) {
			if c, ok := local[name]; ok {
				if !c.known {
					return "", false
				}
				return strconv.FormatInt(c.val, 10), true
			}
			if resolve == nil {
				return "", false
			}
			return resolve(name)
		},
		cache:  map[string]evalVal{},
		seen:   map[string]bool{},
		isType: isType,
	}
	v, ok := st.eval(expr)
	return v.n, ok
}

func charLiteralValue(s string) (int64, bool) {
	if len(s) == 1 {
		return int64(s[0]), true
	}
	if s[0] != '\\' {
		return 0, false
	}
	switch c := s[1]; {
	case c == 'x':
		n, err := strconv.ParseInt(s[2:], 16, 64)
		return n, err == nil
	case c >= '0' && c <= '7':
		n, err := strconv.ParseInt(s[1:], 8, 64)
		return n, err == nil
	default:
		v, ok := map[byte]int64{'n': 10, 't': 9, 'r': 13, 'a': 7, 'b': 8, 'f': 12, 'v': 11, '\\': '\\', '\'': '\'', '"': '"', '?': '?'}[c]
		return v, ok
	}
}

// ConstResolver は名前を一意な #define の置換部（または enum の値）へ引く関数を作る。
// maxLookups は索引を引く回数の上限。
func ConstResolver(ctx context.Context, dir string, maxLookups int) func(string) (string, bool) {
	return newDefineResolver(ctx, dir, "", maxLookups)
}

// ConstResolverProfile は ConstResolver に、ビルドの設定 p（nil 可）の値を先に見させる。
// 設定で切れている #define は候補から外す。
func ConstResolverProfile(ctx context.Context, dir string, maxLookups int, p *Profile) func(string) (string, bool) {
	return p.Resolver(newDefineResolverP(ctx, dir, "", maxLookups, p))
}

// CastTypes はキャストの型の判定（組み込みの整数型と索引の typedef）を返す。
func CastTypes(dir string) func(string) bool { return macroCastTypes(dir) }

// DefineValueText は #define の行（と続きの行）から名前 name の置換部を返す。
func DefineValueText(lines []string, line int, name string) (string, bool) {
	body := extractDefineBlock(lines, line)
	if body == "" {
		return "", false
	}
	return defineReplacement(body, name)
}

// EvalConstExpr は整数の定数式を計算する。resolve は名前を置換部へ引く（nil 可）。
func EvalConstExpr(expr string, resolve func(string) (string, bool), isType func(string) bool) (int64, bool) {
	return evalEnumExpr(expr, nil, resolve, isType)
}
