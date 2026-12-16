package engine

import (
	"context"
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 位置で並べた初期化子（`{ BIO_TYPE_FILE, "FILE pointer", file_write, ... }`）から、
// 関数ポインタのメンバーに入る関数を読む。メンバー名は書かれないので、
// struct の本体に書かれた順で何番目かを数える。

type posTarget struct {
	fn   string
	at   Loc
	decl int // 表の宣言の行
	// table は型の定義と一緒に宣言した表の名前（宣言の行からは読めない）
	table string
}

const (
	positionalTableLimit = 2000
	initializerMaxLines  = 400
)

var reCast = regexp.MustCompile(`^\(\s*[A-Za-z_][\w\s\*]*\)\s*`)

// positionalTargets は owner 型で宣言された表（`TYPE name = { ... }` とその配列）を探し、
// member の位置にある関数名を返す。指示付きの要素（`.x = `）を含む表は、名前で
// 読む側（代入の一覧）に任せて飛ばす。第 2 戻り値は表の検索が上限で切れたこと。
func (e *Engine) positionalTargets(ctx context.Context, owner, member, scope string) ([]posTarget, bool) {
	// 同じタグ名の struct が複数あると、メンバーの順は表のあるファイルに近い定義で決まる。
	// ここではどれかに member があるかだけ見て、順は表ごとに引く
	order, ambiguous := search.StructMembersInOrder(e.Root, owner, "")
	if memberIndex(order, member) < 0 && !ambiguous {
		return nil, false
	}
	var alts []string
	for _, a := range search.StructAliases(e.Root, owner) {
		alts = append(alts, strings.ReplaceAll(regexp.QuoteMeta(a), " ", `\s+`))
	}
	// 型 名前 [配列] =   名前はマクロの ## を含んでよい（openssl の IMPLEMENT_*_meth_func）
	// 名前の後ろの属性（`d_ops __read_mostly =`、`__initdata`、`__section(".x")`）も読む
	pat := `\b(?:` + strings.Join(alts, "|") + `)\s+(?:const\s+)?\**\s*[\w#]+\s*(?:\[[^\]]*\]\s*)*(?:__\w+(?:\([^)]*\))?\s*)*=`
	found, err := search.SearchHits(ctx, search.Options{
		Pattern: pat, Dir: scope, Regex: true, CaseSensitive: true,
		FileGlob: sourceGlob, ContextLines: -1, MaxResults: positionalTableLimit,
	})
	if err != nil {
		return nil, false
	}
	var out []posTarget
	for _, m := range found.Matches {
		ord, amb := search.StructMembersInOrder(e.Root, owner, m.File)
		idx := memberIndex(ord, member)
		if idx < 0 || amb {
			continue // 近さでも決められない定義の食い違いは、間違った関数を返すより読まない
		}
		lines, err := e.tableLines(m.File)
		if err != nil {
			continue
		}
		out = append(out, e.rowTargets(m.File, lines, m.Line, idx, member, "")...)
	}
	// 型の定義と一緒に宣言した表（`static const struct { ... } tbl[] = {`）
	if name, file, line := e.inlineTable(owner); name != "" && (scope == "" || exactFile(scope, e.Root) || strings.HasPrefix(e.Rel(file), strings.TrimSuffix(e.Rel(scope), "/")+"/")) {
		ord, amb := search.StructMembersInOrder(e.Root, owner, file)
		if idx := memberIndex(ord, member); idx >= 0 && !amb {
			if lines, err := e.tableLines(file); err == nil {
				out = append(out, e.rowTargets(file, lines, line, idx, member, name)...)
			}
		}
	}
	return out, found.Truncated
}

// rowTargets は decl 行から始まる表の各並びの、member（idx 番目）に入っている関数を返す。
func (e *Engine) rowTargets(absFile string, lines []string, decl, idx int, member, table string) []posTarget {
	var out []posTarget
	budget := macroRowBytes
	for _, row := range e.tableRows(lines, decl, &budget) {
		v, ok := rowValue(row, idx, member)
		if !ok {
			continue
		}
		for _, f := range e.elemFuncs(v, &budget) {
			at := Loc{File: e.Rel(absFile), Line: f.line}
			// 表の中で取り込んだ並びのヘッダーから来た要素は、ヘッダーの行を指す
			if hl, ok := e.xmacroAt(absFile, f.line, f.text); ok {
				at = hl
			}
			out = append(out, posTarget{fn: f.text, at: at, decl: decl, table: table})
		}
	}
	return out
}

// memberIndex は order の中で member が何番目かを返す（無ければ -1）。
func memberIndex(order []search.Member, member string) int {
	for i, m := range order {
		if m.Name == member {
			return i
		}
	}
	return -1
}

// initElem は初期化子の要素1つ（前後の空白を落とした文字列と、始まりの行）。
type initElem struct {
	text string
	line int
}

// initTok は初期化子の文字1つと、その行。
type initTok struct {
	ch   byte
	line int
}

// initializerRows は start 行の `= { ... }` を読み、要素の並びを返す。表の配列
// （`{ {a, b}, {c, d} }`）なら表ごとの並びを、1 つの表なら 1 つだけ返す。
// 指示付きの要素を含む表、閉じない（大きすぎる）初期化子、`{` で始まらない
// 初期化子（`= f();`）は返さない。
func initializerRows(lines []string, start int) [][]initElem {
	toks, ok := initializerTokens(lines, start)
	if !ok {
		return nil
	}
	top := splitElems(toks)
	if len(top) == 0 {
		return nil
	}
	nested := true
	for _, el := range top {
		if len(el) == 0 || el[0].ch != '{' {
			nested = false
			break
		}
	}
	var rows [][]initElem
	if nested {
		for _, el := range top {
			rows = append(rows, toElems(splitElems(el[1:len(el)-1])))
		}
	} else {
		rows = [][]initElem{toElems(top)}
	}
	out := rows[:0]
	for _, r := range rows {
		if !hasDesignator(r) {
			out = append(out, r)
		}
	}
	return out
}

// isZeroCond は #if の条件が 0 そのものか（`0 /* old */`、`(0)` も 0 と読む）。
func isZeroCond(cond string) bool {
	cond = stripCommentsKeepQuotes(cond)
	cond = strings.TrimSpace(cond)
	for strings.HasPrefix(cond, "(") && strings.HasSuffix(cond, ")") {
		cond = strings.TrimSpace(cond[1 : len(cond)-1])
	}
	return cond == "0"
}

// initializerTokens は `=` の後の最初の `{` から対応する `}` までの中身を、コメントと
// 行の継続（`\`）を落として返す。文字列と文字の中はそのまま残す。
func initializerTokens(lines []string, start int) ([]initTok, bool) {
	var toks []initTok
	depth := 0
	seenEq, opened := false, false
	inStr, inChr, inBlock := false, false, false
	// 表の中の #ifdef / #else / #endif の行は要素ではない。#else 側（#elif 側）は読まず、
	// 最初の側だけを要素にする（両方読むと、位置で並べた表の位置がずれる）
	// `#if 0` の側は読まず、次の側（#else）を読む
	type ppFrame struct{ skip, taken bool }
	var ppSkip []ppFrame
	skipping := func() bool {
		for _, f := range ppSkip {
			if f.skip {
				return true
			}
		}
		return false
	}
	for ln := start; ln <= len(lines) && ln < start+initializerMaxLines; ln++ {
		l := strings.TrimRight(lines[ln-1], " \t\r")
		if opened && !inBlock {
			if t := strings.TrimSpace(l); strings.HasPrefix(t, "#") {
				d := strings.TrimSpace(t[1:])
				switch {
				case strings.HasPrefix(d, "if"):
					zero := isZeroCond(strings.TrimPrefix(d, "if"))
					ppSkip = append(ppSkip, ppFrame{skip: zero, taken: !zero})
				case strings.HasPrefix(d, "el") && len(ppSkip) > 0:
					f := &ppSkip[len(ppSkip)-1]
					f.skip = f.taken
					f.taken = true
				case strings.HasPrefix(d, "endif") && len(ppSkip) > 0:
					ppSkip = ppSkip[:len(ppSkip)-1]
				}
				continue
			}
			if skipping() {
				continue
			}
		}
		l = strings.TrimSuffix(l, "\\")
		for i := 0; i < len(l); i++ {
			ch := l[i]
			switch {
			case inBlock:
				if ch == '*' && i+1 < len(l) && l[i+1] == '/' {
					inBlock = false
					i++
				}
				continue
			case inStr || inChr:
				toks = append(toks, initTok{ch, ln})
				if ch == '\\' && i+1 < len(l) {
					i++
					toks = append(toks, initTok{l[i], ln})
				} else if (inStr && ch == '"') || (inChr && ch == '\'') {
					inStr, inChr = false, false
				}
				continue
			case ch == '/' && i+1 < len(l) && l[i+1] == '/':
				i = len(l)
				continue
			case ch == '/' && i+1 < len(l) && l[i+1] == '*':
				inBlock = true
				i++
				continue
			}
			if !seenEq {
				if ch == '=' {
					seenEq = true
				}
				continue
			}
			if !opened {
				switch ch {
				case '{':
					opened, depth = true, 1
				case ' ', '\t':
				default:
					return nil, false // `= f();` のような { で始まらない初期化子
				}
				continue
			}
			switch ch {
			case '"':
				inStr = true
			case '\'':
				inChr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return toks, true
				}
			}
			toks = append(toks, initTok{ch, ln})
		}
	}
	return nil, false
}

// splitElems は toks を、括弧と波括弧の外にあるカンマで分ける。各要素の前後の空白は落とす。
func splitElems(toks []initTok) [][]initTok {
	var out [][]initTok
	var cur []initTok
	depth := 0
	inStr, inChr := false, false
	push := func() {
		el := trimToks(cur)
		if len(el) > 0 {
			out = append(out, el)
		}
		cur = nil
	}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case inStr || inChr:
			if t.ch == '\\' && i+1 < len(toks) {
				cur = append(cur, t)
				i++
				t = toks[i]
			} else if (inStr && t.ch == '"') || (inChr && t.ch == '\'') {
				inStr, inChr = false, false
			}
		case t.ch == '"':
			inStr = true
		case t.ch == '\'':
			inChr = true
		case t.ch == '(' || t.ch == '{' || t.ch == '[':
			depth++
		case t.ch == ')' || t.ch == '}' || t.ch == ']':
			depth--
		case t.ch == ',' && depth == 0:
			push()
			continue
		}
		cur = append(cur, t)
	}
	push()
	return out
}

func trimToks(ts []initTok) []initTok {
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' }
	for len(ts) > 0 && isSpace(ts[0].ch) {
		ts = ts[1:]
	}
	for len(ts) > 0 && isSpace(ts[len(ts)-1].ch) {
		ts = ts[:len(ts)-1]
	}
	return ts
}

func toElems(els [][]initTok) []initElem {
	out := make([]initElem, 0, len(els))
	for _, el := range els {
		var b strings.Builder
		for _, t := range el {
			b.WriteByte(t.ch)
		}
		out = append(out, initElem{text: b.String(), line: el[0].line})
	}
	return out
}

func hasDesignator(es []initElem) bool {
	for _, e := range es {
		if strings.HasPrefix(e.text, ".") || strings.HasPrefix(e.text, "[") {
			return true
		}
	}
	return false
}
