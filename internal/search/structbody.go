package search

import (
	"regexp"
	"strings"
)

// struct / union の本体を、書かれた順・入れ子のまま読む（`members TYPE` と配置の見積もり）。
//
// parseStructBody（型を辿るときと初期化子の位置合わせ用）は入れ子を平らにしてメンバーの名前だけを
// 拾う。配置を見積もるには、入れ子の struct / union の形、ビットフィールドの幅、配列の
// 大きさの式、宣言の行（#if の条件を引くため）、packed / aligned の指定が要るので、
// 別に読む。字面だけを読み、マクロは展開しない（マクロが作るメンバーは Macro の印を付けて
// 大きさの分からないメンバーとして残す）。

// BodyMember は本体の宣言 1 つの宣言子 1 つ。
type BodyMember struct {
	// Name はメンバー名。名前の無い入れ子（匿名 struct / union）と名前の無い
	// ビットフィールド（`int : 3;`）、マクロが作るメンバーでは空
	Name string
	// Type は宣言子を除いた型（"unsigned int"、"struct list_head"、"STACK_OF(X509)"）
	Type string
	// Ptr は宣言子の * の数（`char **argv` は 2）
	Ptr int
	// Array は配列の大きさの式（外側から。`[]` は ""）
	Array []string
	// Bits はビットフィールドの幅の式（ビットフィールドでなければ ""）
	Bits    string
	FuncPtr bool
	// Macro は宣言子を読めなかった文（`DECLARE_BITMAP(x, 8);` のようにマクロがメンバーを作る）
	Macro bool
	Line  int // 宣言の始まりの行（1 始まり）
	// Nested はその場で定義された入れ子の struct / union の本体
	Nested *StructBody
	// Packed / Aligned はメンバーに付いた __attribute__((packed)) / aligned(N) の指定
	// （Aligned は N の式。引数の無い aligned は "?"）
	Packed  bool
	Aligned string
	Text    string // 宣言の文（表示用。空白を詰めたもの）
}

// StructBody は struct / union の本体 1 つ。
type StructBody struct {
	Kind string // "struct" / "union"
	Tag  string // タグ名（入れ子の匿名なら空）
	File string
	Line int // 定義の行（1 始まり。入れ子ならその struct / union の書き始めの行）
	// DefLine は一番外側の定義の行（入れ子でも同じ）。#if の条件のうち、定義そのものを
	// 囲むものを外すのに使う
	DefLine int
	Members []BodyMember
	Packed  bool
	Aligned string
	// Pragma は、定義のファイルの定義より前か本体の中に `#pragma pack` があること
	// （配置の見積もりはこれを読まない）
	Pragma bool
}

// StructBodyOf は struct / union の owner（タグ名）の本体を索引の場所から読む。
// 同じタグ名の定義が複数あれば near（問い合わせ元のファイル、空なら見ない）に近いものを
// 選ぶ（StructMembersInOrder と同じ決め方）。ambiguous は中身の違う定義を決められなかったこと。
func StructBodyOf(root, owner, near string) (body *StructBody, ambiguous bool, ok bool) {
	defs := structDefsFromSource(root, owner)
	if len(defs) == 0 {
		return nil, false, false
	}
	members, amb := structMembersFromSource(root, owner, near)
	pick := defs[0]
	for _, d := range defs {
		if sameMemberNames(d.members, members) {
			pick = d
			break
		}
	}
	lines, err := CachedLines(pick.file)
	if err != nil {
		return nil, false, false
	}
	b := ParseStructBodyAt(lines, pick.line)
	if b == nil {
		return nil, false, false
	}
	b.Tag = owner
	b.setFile(pick.file, b.Line)
	return b, amb, true
}

// setFile は本体と入れ子の本体にファイルと一番外側の定義の行を入れる。
func (b *StructBody) setFile(file string, defLine int) {
	b.File, b.DefLine = file, defLine
	for i := range b.Members {
		if n := b.Members[i].Nested; n != nil {
			n.setFile(file, defLine)
		}
	}
}

// bodyReader は本体を 1 文字ずつ読む。プリプロセッサの行は飛ばす。
type bodyReader struct {
	code   []string
	raw    []string
	line   int // 0 始まり
	col    int
	pragma bool
}

// next は次の文字とその行（1 始まり）を返す。終わりなら 0。
func (r *bodyReader) next() (byte, int) {
	for r.line < len(r.code) {
		l := r.code[r.line]
		if r.col == 0 && strings.HasPrefix(strings.TrimSpace(l), "#") {
			// 指令の行（続きの行も）は文の一部にしない。#if の条件は行で別に引く
			for {
				if strings.Contains(r.raw[r.line], "#pragma") && strings.Contains(r.raw[r.line], "pack") {
					r.pragma = true
				}
				cont := strings.HasSuffix(strings.TrimRight(r.raw[r.line], " \t"), "\\")
				r.line++
				if !cont || r.line >= len(r.code) {
					break
				}
			}
			continue
		}
		if r.col >= len(l) {
			r.line++
			r.col = 0
			return '\n', r.line
		}
		c := l[r.col]
		r.col++
		return c, r.line + 1
	}
	return 0, 0
}

// ParseStructBodyAt は defLine（1 始まり）から始まる struct / union の定義を読む。
// 本体（{ ... }）が近くに無ければ nil。
func ParseStructBodyAt(lines []string, defLine int) *StructBody {
	if defLine < 1 || defLine > len(lines) {
		return nil
	}
	code := codeOnlyLines(lines)
	r := &bodyReader{code: code, raw: lines, line: defLine - 1}
	// 定義の前に #pragma pack があれば、それが効いているかもしれない
	for i := 0; i < defLine-1; i++ {
		if t := strings.TrimSpace(code[i]); strings.HasPrefix(t, "#") && strings.Contains(t, "pragma") && strings.Contains(t, "pack") {
			r.pragma = true
			break
		}
	}
	var head strings.Builder
	for {
		c, ln := r.next()
		if c == 0 || ln > defLine+6 {
			return nil // 定義の行の近くに { が無い（前方宣言など）
		}
		if c == ';' {
			return nil
		}
		if c == '{' {
			break
		}
		head.WriteByte(c)
	}
	h := head.String()
	b := r.block(aggregateKind(h), defLine)
	tail := r.until(';')
	stripAttrs(h+" "+tail, &b.Packed, &b.Aligned)
	b.Pragma = r.pragma
	b.setFile("", defLine)
	return b
}

var reEnumHead = regexp.MustCompile(`\benum\b`)

var reAggregate = regexp.MustCompile(`\b(struct|union)\b`)

func aggregateKind(head string) string {
	if m := reAggregate.FindAllString(head, -1); len(m) > 0 {
		return m[len(m)-1]
	}
	return "struct"
}

// until は c（括弧の外）までを読んで返す。
func (r *bodyReader) until(stop byte) string {
	var b strings.Builder
	depth := 0
	for {
		c, _ := r.next()
		switch c {
		case 0:
			return b.String()
		case '(':
			depth++
		case ')':
			depth--
		}
		if c == stop && depth <= 0 {
			return b.String()
		}
		b.WriteByte(c)
	}
}

// block は { の次から対応する } までを読む。
func (r *bodyReader) block(kind string, line int) *StructBody {
	b := &StructBody{Kind: kind, Line: line}
	var cur strings.Builder
	curLine := 0
	depth := 0 // 丸括弧の深さ（`struct_group(x, int a; int b;)` の ; は文の終わりではない）
	for {
		c, ln := r.next()
		switch {
		case c == 0:
			return b
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '}' && depth <= 0:
			if s := strings.TrimSpace(cur.String()); s != "" {
				b.Members = append(b.Members, declMembers(s, curLine)...)
			}
			return b
		case c == '{' && depth <= 0:
			head := cur.String()
			hl := curLine
			if hl == 0 {
				hl = ln
			}
			if reEnumHead.MatchString(head) {
				// 本体の中で定義する enum（`enum { A, B } state;`）: 値の並びは読まず、
				// 宣言子だけを enum の型のメンバーにする
				r.until('}')
				tail := r.until(';')
				if strings.TrimSpace(tail) != "" {
					b.Members = append(b.Members, declMembers(strings.TrimSpace(head)+" "+tail, hl)...)
				}
				cur.Reset()
				curLine = 0
				continue
			}
			nested := r.block(aggregateKind(head), hl)
			tail := r.until(';')
			stripAttrs(head+" "+tail, &nested.Packed, &nested.Aligned)
			b.Members = append(b.Members, nestedMembers(nested, tail, hl)...)
			cur.Reset()
			curLine = 0
			continue
		case c == ';' && depth <= 0:
			if s := strings.TrimSpace(cur.String()); s != "" {
				b.Members = append(b.Members, declMembers(s, curLine)...)
			}
			cur.Reset()
			curLine = 0
			continue
		}
		if curLine == 0 && c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			curLine = ln
		}
		cur.WriteByte(c)
	}
}

// nestedMembers は入れ子の本体のあとの宣言子（`} u, *p;`）からメンバーを作る。
// 宣言子が無ければ名前の無い入れ子（中身は外側の名前で触れる）。
func nestedMembers(nested *StructBody, tail string, line int) []BodyMember {
	var packed bool
	var aligned string
	tail = stripAttrs(tail, &packed, &aligned)
	tail = strings.TrimSpace(tail)
	text := nested.Kind + " { ... }"
	if tail == "" {
		return []BodyMember{{Type: nested.Kind, Nested: nested, Line: line, Text: text}}
	}
	var out []BodyMember
	for _, piece := range splitTopLevelCommas(tail) {
		m, ok := declarator(strings.TrimSpace(piece))
		if !ok {
			continue
		}
		m.Type, m.Nested, m.Line, m.Text = nested.Kind, nested, line, text+" "+strings.TrimSpace(piece)
		out = append(out, m.BodyMember)
	}
	return out
}

var reSpaces = regexp.MustCompile(`\s+`)

// declMembers は 1 つの宣言の文（; の手前まで）を宣言子ごとのメンバーにする。
func declMembers(stmt string, line int) []BodyMember {
	text := strings.TrimSpace(reSpaces.ReplaceAllString(stmt, " "))
	var packed bool
	var aligned string
	s := strings.TrimSpace(stripTrailingAttrs(stripAttrs(text, &packed, &aligned)))
	for _, kw := range []string{"static_assert", "_Static_assert", "BUILD_BUG_ON"} {
		if strings.HasPrefix(s, kw) {
			return nil
		}
	}
	if m, ok := linuxStructGroup(s, line, text); ok {
		return []BodyMember{m}
	}
	pieces := splitTopLevelCommas(s)
	first := strings.TrimSpace(pieces[0])
	var out []BodyMember
	// 関数ポインタ: `void (*name)(int a, int b)`（引数のカンマで割らない）
	if m := reFuncPtrMember.FindStringSubmatchIndex(s); m != nil && strings.HasSuffix(strings.TrimSpace(s), ")") {
		typ := strings.TrimSpace(s[:m[0]])
		name := s[m[2]:m[3]]
		mem := BodyMember{Name: name, Type: typ, FuncPtr: true, Line: line, Packed: packed, Aligned: aligned, Text: text}
		// `void (*fns[4])(void)` の配列
		mem.Array = arrayDims(strings.TrimSpace(s[m[3]:m[1]]))
		return []BodyMember{mem}
	}
	// 型の部分: 先頭の宣言子から名前と * と [] とビット幅を外した残り
	m, ok := declarator(first)
	if !ok {
		return []BodyMember{{Type: s, Macro: true, Line: line, Text: text}}
	}
	typ := strings.TrimSpace(first[:m.start])
	if m.Name != "" && isCKeyword(m.Name) {
		// `unsigned int : 3;`（名前の無いビットフィールド）なら、名前に見えたのは型の語
		if m.Bits == "" {
			return []BodyMember{{Type: s, Macro: true, Line: line, Text: text}}
		}
		typ = strings.TrimSpace(typ + " " + m.Name)
		m.Name = ""
	}
	if typ == "" {
		// 型の無い文（`MEMBERS_OF_X` のようにマクロがメンバーを並べる）
		return []BodyMember{{Type: s, Macro: true, Line: line, Text: text}}
	}
	for i, piece := range pieces {
		d := m
		if i > 0 {
			var ok bool
			d, ok = declarator(strings.TrimSpace(piece))
			if !ok {
				continue
			}
		}
		d.Type, d.Line, d.Packed, d.Aligned, d.Text = typ, line, packed, aligned, text
		out = append(out, d.BodyMember)
	}
	return out
}

var reStructGroup = regexp.MustCompile(`^(struct_group|struct_group_attr|struct_group_tagged|__struct_group)\s*\(`)

// linuxStructGroup は Linux の struct_group(NAME, MEMBERS...) を読む。中身は MEMBERS を並べた
// 名前の無い struct と、同じ中身の NAME という struct の union なので、大きさは MEMBERS の
// struct と同じ。NAME のメンバーとして、中身を入れ子にして返す。中の #if は読めない
// （中身は 1 つの文として読むため。行は struct_group の行になる）。
func linuxStructGroup(s string, line int, text string) (BodyMember, bool) {
	m := reStructGroup.FindStringSubmatch(s)
	if m == nil || !strings.HasSuffix(s, ")") {
		return BodyMember{}, false
	}
	open := strings.Index(s, "(")
	end := matchParen(s, open)
	if end != len(s)-1 {
		return BodyMember{}, false
	}
	args := splitTopLevelCommas(s[open+1 : end])
	// 名前と中身の始まり: struct_group(NAME, ...) / _attr(NAME, ATTRS, ...) /
	// _tagged(TAG, NAME, ...) / __struct_group(TAG, NAME, ATTRS, ...)
	nameAt, from := 0, 1
	switch m[1] {
	case "struct_group_attr":
		nameAt, from = 0, 2
	case "struct_group_tagged":
		nameAt, from = 1, 2
	case "__struct_group":
		nameAt, from = 1, 3
	}
	if len(args) < from {
		return BodyMember{}, false
	}
	inner := strings.Join(args[from:], ",")
	body := ParseStructBodyAt([]string{"struct {" + inner + "}"}, 1)
	if body == nil {
		return BodyMember{}, false
	}
	setLines(body, line)
	if m[1] == "struct_group_attr" || m[1] == "__struct_group" {
		stripAttrs(args[from-1], &body.Packed, &body.Aligned)
	}
	return BodyMember{Name: strings.TrimSpace(args[nameAt]), Type: "struct", Nested: body, Line: line, Text: text}, true
}

func setLines(b *StructBody, line int) {
	b.Line = line
	for i := range b.Members {
		b.Members[i].Line = line
		if n := b.Members[i].Nested; n != nil {
			setLines(n, line)
		}
	}
}

type parsedDecl struct {
	BodyMember
	start int // 宣言子（* を含む）の始まり
}

var reDeclTail = regexp.MustCompile(`(\**)\s*([A-Za-z_]\w*)?\s*((?:\[[^\]]*\]\s*)*)$`)

// declarator は宣言子（`*name[4][N]`、`flags : 3`、`: 2`）を読む。
func declarator(s string) (parsedDecl, bool) {
	var d parsedDecl
	// ビットフィールドの幅（括弧の外の最後の :）
	if i := topLevelColon(s); i >= 0 {
		d.Bits = strings.TrimSpace(s[i+1:])
		s = strings.TrimRight(s[:i], " \t")
	}
	m := reDeclTail.FindStringSubmatchIndex(s)
	if m == nil {
		return d, false
	}
	if m[4] < 0 {
		// 名前が無い: 名前の無いビットフィールドだけを受ける
		if d.Bits == "" {
			return d, false
		}
		d.start = len(s)
		return d, true
	}
	d.Name = s[m[4]:m[5]]
	d.Ptr = m[3] - m[2]
	d.start = m[2]
	if m[2] == m[3] {
		// * が名前に付いていないときも、型の側の * を宣言子に数える（`char *name`）
		j := m[4]
		for j > 0 && (s[j-1] == ' ' || s[j-1] == '*') {
			j--
		}
		d.Ptr = strings.Count(s[j:m[4]], "*")
		d.start = j
	}
	if m[6] >= 0 {
		d.Array = arrayDims(s[m[6]:m[7]])
	}
	return d, true
}

// topLevelColon は括弧の外の : の位置（無ければ -1）。`a ? b : c` は宣言に出ない。
func topLevelColon(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ':':
			if depth == 0 && (i+1 >= len(s) || s[i+1] != ':') && (i == 0 || s[i-1] != ':') {
				return i
			}
		}
	}
	return -1
}

var reArrayDim = regexp.MustCompile(`\[([^\]]*)\]`)

func arrayDims(s string) []string {
	var out []string
	for _, m := range reArrayDim.FindAllStringSubmatch(s, -1) {
		out = append(out, strings.TrimSpace(m[1]))
	}
	return out
}

// 属性の書き方。GCC の __attribute__ と、よく使われるそれを包むマクロ
var (
	reAttrStart     = regexp.MustCompile(`\b(?:__attribute__|__attribute|__declspec|alignas|_Alignas|pg_attribute_aligned|pg_attribute_packed|__aligned|__packed|__randomize_layout|__no_randomize_layout|____cacheline_aligned_in_smp|____cacheline_aligned|__cacheline_aligned_in_smp|__cacheline_aligned)\b`)
	reAlignedInside = regexp.MustCompile(`\b_*aligned_*\s*\(\s*(.*?)\s*\)\s*$`)
)

// stripAttrs は s から属性を外し、packed / aligned の指定を拾う。
func stripAttrs(s string, packed *bool, aligned *string) string {
	for {
		loc := reAttrStart.FindStringIndex(s)
		if loc == nil {
			return s
		}
		name := s[loc[0]:loc[1]]
		end := loc[1]
		args := ""
		j := end
		for j < len(s) && s[j] == ' ' {
			j++
		}
		if j < len(s) && s[j] == '(' {
			k := matchParen(s, j)
			if k < 0 {
				k = len(s) - 1
			}
			args = s[j+1 : k]
			end = k + 1
		}
		switch name {
		case "__packed", "pg_attribute_packed":
			*packed = true
		case "__aligned", "pg_attribute_aligned", "alignas", "_Alignas":
			*aligned = strings.TrimSpace(args)
		case "____cacheline_aligned", "____cacheline_aligned_in_smp", "__cacheline_aligned", "__cacheline_aligned_in_smp":
			*aligned = "SMP_CACHE_BYTES"
		case "__attribute__", "__attribute", "__declspec":
			inner := strings.TrimSpace(args)
			inner = strings.TrimSuffix(strings.TrimPrefix(inner, "("), ")")
			for _, a := range splitTopLevelCommas(inner) {
				a = strings.TrimSpace(a)
				switch {
				case a == "packed" || a == "__packed__":
					*packed = true
				case strings.Contains(a, "aligned") || strings.HasPrefix(a, "align("):
					if m := reAlignedInside.FindStringSubmatch(a); m != nil {
						*aligned = m[1]
					} else if strings.HasPrefix(a, "align(") {
						*aligned = strings.TrimSuffix(strings.TrimPrefix(a, "align("), ")")
					} else {
						*aligned = "?"
					}
				}
			}
		}
		s = s[:loc[0]] + " " + s[end:]
	}
}

// matchParen は s[i] の ( に対応する ) の位置（無ければ -1）。
func matchParen(s string, i int) int {
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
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

// TypedefOf は typedef 名の実体の型の文字列を返す（ctags の typeref。"struct X *"、
// "unsigned int"、"int (*)(int a)"）。索引に無ければ ok=false。
func TypedefOf(root, name string) (string, bool) {
	t, ok := typeSymbols(root).Typedefs[name]
	return t, ok
}

// MacroIsEmpty は name が置換部の空の #define（postgres の FLEXIBLE_ARRAY_MEMBER）だけで
// 定義されているかを返す。配列の大きさに書かれていれば、大きさの無い末尾の配列。
func MacroIsEmpty(root, name string) bool {
	hits, err := CtagsFindDefinitions(name, root)
	if err != nil {
		return false
	}
	seen := false
	for _, h := range hits {
		if h.Kind != "define" && h.Kind != "macro" {
			continue
		}
		lines, err := CachedLines(h.File)
		if err != nil || h.Line < 1 || h.Line > len(lines) {
			return false
		}
		// 置換部の読み出し（DefineValueText）は空の置換部を「読めない」とするので、行を直に見る
		code, inComment := stripCommentsStateful(lines[h.Line-1], false)
		m := reDefineHead.FindStringSubmatch(code)
		if m == nil || m[1] != name || m[2] == "(" || inComment || strings.TrimSpace(m[3]) != "" {
			return false
		}
		seen = true
	}
	return seen
}

// ArrayDimsOf は `[4][N]` の大きさの式を外側から返す（`[]` は ""）。
func ArrayDimsOf(s string) []string { return arrayDims(s) }

// trailingAttrNames は宣言子の後ろ（名前や [] の後ろ）に書かれる属性のマクロ。Linux は
// `char name[16] __nonstring;`、`u8 data[] __counted_by(len);` のように書く。
var trailingAttrNames = map[string]bool{
	"__nonstring": true, "__counted_by": true, "__counted_by_le": true, "__counted_by_be": true,
	"__guarded_by": true, "__pt_guarded_by": true, "__aligned_largest": true, "__randomize_layout": true,
	"__no_randomize_layout": true, "__packed": true, "__rcu": true, "__user": true, "__iomem": true,
	"__percpu": true, "__force": true, "__private": true, "__deprecated": true, "__maybe_unused": true,
	"__used": true, "__unused": true, "__must_check": true, "__ro_after_init": true,
}

var reTrailingWord = regexp.MustCompile(`\s([A-Za-z_]\w*)\s*$`)

// stripTrailingAttrs は宣言の後ろの属性のマクロ（`__nonstring`、`__counted_by(n)`）を外す。
// 外すのは、既知の名前か、前が ] か宣言子の名前で、__ で始まる語（その後ろの括弧ごと）だけ。
// `int __pad;` の __pad は前に名前が無い（型の語だけ）ので、メンバーの名前として残す。
func stripTrailingAttrs(s string) string {
	for {
		t := strings.TrimRight(s, " \t")
		cut := -1
		if strings.HasSuffix(t, ")") {
			open := -1
			depth := 0
			for i := len(t) - 1; i >= 0; i-- {
				if t[i] == ')' {
					depth++
				} else if t[i] == '(' {
					depth--
					if depth == 0 {
						open = i
						break
					}
				}
			}
			if open > 0 {
				if m := reTrailingWord.FindStringSubmatchIndex(t[:open]); m != nil {
					w := t[m[2]:m[3]]
					if trailingAttrNames[w] || strings.HasPrefix(w, "__") && attrHasDeclBefore(t[:m[2]]) {
						cut = m[2]
					}
				}
			}
		} else if m := reTrailingWord.FindStringSubmatchIndex(t); m != nil {
			w := t[m[2]:m[3]]
			if (trailingAttrNames[w] || strings.HasPrefix(w, "__")) && attrHasDeclBefore(t[:m[2]]) {
				cut = m[2]
			}
		}
		if cut < 0 {
			return s
		}
		s = t[:cut]
	}
}

// attrHasDeclBefore は before（属性の語の前）が宣言子で終わるか: ] で終わるか、
// 型の語と名前の 2 語以上（* を含む）が並んでいるか。
func attrHasDeclBefore(before string) bool {
	b := strings.TrimRight(before, " \t")
	if strings.HasSuffix(b, "]") {
		return true
	}
	fs := strings.Fields(strings.ReplaceAll(b, "*", " * "))
	if len(fs) < 2 {
		return false
	}
	last := fs[len(fs)-1]
	if last == "*" || isCKeyword(last) {
		return false
	}
	// `struct list_head __pad` の list_head はタグ名で、宣言子の名前ではない
	if prev := fs[len(fs)-2]; prev == "struct" || prev == "union" || prev == "enum" {
		return false
	}
	// `unsigned long __pad` の long のように、最後が型の語なら名前ではない
	switch last {
	case "long", "short", "int", "char", "signed", "unsigned", "double", "float", "_Bool", "bool":
		return false
	}
	return true
}
