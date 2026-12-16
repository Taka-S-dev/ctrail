package engine

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 関数ポインタの配列（`PARSE_FN tbl[] = { p1, p2 }; tbl[i](x)`、`c->tbl[i](x)`）の中身と、
// 初期化子の中のマクロ（`ENTRY(1, p1)`）、いったんローカル変数に入れた関数ポインタ
// （`f = ops[i].parse; f(x)`）の出どころを読む。

// subsPat は変数やメンバーの後ろの添字（無くてもよい）。
const subsPat = `(?:\s*\[[^\[\]]*\])*`

// arrayStore は配列の要素に入れている関数 1 つ。
type arrayStore struct {
	fn   string
	at   Loc
	site search.CallSite
}

const (
	// macroRowDepth は初期化子の要素のマクロを展開する段の上限。
	macroRowDepth = 3
	// macroRowBytes は 1 つの初期化子で展開してよい本体の合計。自分を何度も呼ぶマクロ
	// （`#define A(x) { A(x), A(x) }`）は、段を限っても幅で膨らむ
	macroRowBytes = 1 << 18
	// initNestMax は読む波括弧の入れ子の深さ
	initNestMax = 32
)

var reElemCall = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\((.*)\)$`)

// expandElems は初期化子の要素のうち、マクロの呼び出し（`ENTRY(1, p1)`）を本体に置き換える。
// 展開した要素の行は、呼び出しの行のまま。マクロでないもの（`sizeof(x)`）はそのまま残す。
//
// budget は展開してよい残りのバイト数。使い切ったら、残りは展開せずに返す。
func (e *Engine) expandElems(els [][]initTok, depth int, budget *int) [][]initTok {
	if depth <= 0 {
		return els
	}
	var out [][]initTok
	for _, el := range els {
		m := reElemCall.FindStringSubmatch(initText(el))
		if m == nil || cKeyword[m[1]] || *budget <= 0 {
			out = append(out, el)
			continue
		}
		body, ok := e.expandDeclMacro(m[1], m[2])
		if !ok {
			out = append(out, el)
			continue
		}
		*budget -= len(body) + 1
		if *budget < 0 {
			out = append(out, el)
			continue
		}
		toks := make([]initTok, 0, len(body))
		for i := 0; i < len(body); i++ {
			ch := body[i]
			if ch == '\n' {
				ch = ' '
			}
			toks = append(toks, initTok{ch, el[0].line})
		}
		out = append(out, e.expandElems(splitElems(toks), depth-1, budget)...)
	}
	return out
}

func initText(ts []initTok) string {
	b := make([]byte, len(ts))
	for i, t := range ts {
		b[i] = t.ch
	}
	return string(b)
}

// tableRows は initializerRows に、要素をマクロで書いた表を足したもの。マクロの中の
// 指示付きの要素（`{ .parse = f }`）は、字面の検索では見つからないので、その並びも返す。
//
// budget は展開してよい残りのバイト数で、並びの要素を読む elemFuncs にも同じものを渡す
// （要素ごとに数え直すと、行の多い表では合計が膨らむ）。
func (e *Engine) tableRows(lines []string, start int, budget *int) [][]initElem {
	toks, ok := initializerTokens(lines, start)
	if !ok {
		return nil
	}
	top := splitElems(toks)
	macro := false
	for _, el := range top {
		if m := reElemCall.FindStringSubmatch(initText(el)); m != nil && !cKeyword[m[1]] {
			macro = true
			break
		}
	}
	if !macro {
		return initializerRows(lines, start)
	}
	var rows [][]initElem
	var flat [][]initTok
	nested := false
	for _, el := range top {
		for _, x := range e.expandElems([][]initTok{el}, macroRowDepth, budget) {
			if len(x) > 1 && x[0].ch == '{' && x[len(x)-1].ch == '}' {
				nested = true
				row := toElems(splitElems(x[1 : len(x)-1]))
				// 表に直に書いた指示付きの要素は、名前で読む側（代入の一覧）が拾う
				if !hasDesignator(row) || el[0].ch != '{' {
					rows = append(rows, row)
				}
				continue
			}
			flat = append(flat, x)
		}
	}
	if nested {
		return rows
	}
	if r := toElems(flat); !hasDesignator(r) {
		return [][]initElem{r}
	}
	return nil
}

// rowValue は並び row の、member（書かれた順で idx 番目）に入る要素を返す。
func rowValue(row []initElem, idx int, member string) (initElem, bool) {
	if hasDesignator(row) {
		re := regexp.MustCompile(`^\.\s*` + regexp.QuoteMeta(member) + subsPat + `\s*=\s*`)
		for _, el := range row {
			if loc := re.FindStringIndex(el.text); loc != nil {
				return initElem{text: el.text[loc[1]:], line: el.line}, true
			}
		}
		return initElem{}, false
	}
	if idx < 0 || idx >= len(row) {
		return initElem{}, false
	}
	return row[idx], true
}

// elemFuncs は要素 1 つに書かれた関数の名前を返す。`(cast)&f` は f、波括弧で囲んだ並び
// （配列のメンバー `{ f, g }`）はその中身。
func (e *Engine) elemFuncs(el initElem, budget *int) []initElem {
	toks := make([]initTok, len(el.text))
	for i := 0; i < len(el.text); i++ {
		toks[i] = initTok{el.text[i], el.line}
	}
	return e.tokFuncs([][]initTok{toks}, macroRowDepth, 0, budget)
}

var reElemDesig = regexp.MustCompile(`^(?:\[[^\]]*\]\s*)+=\s*`)

// tokFuncs は要素の並びに書かれた関数の名前を返す。depth はマクロを展開してよい残りの段で、
// 展開した中身の波括弧へ入るときは 1 つ減らす（減らさないと、自分を波括弧の中で呼ぶ
// マクロで終わらない）。nest は波括弧の入れ子の深さ。
func (e *Engine) tokFuncs(els [][]initTok, depth, nest int, budget *int) []initElem {
	if nest > initNestMax {
		return nil
	}
	var out []initElem
	for _, src := range els {
		if loc := reElemDesig.FindStringIndex(initText(src)); loc != nil {
			src = trimToks(src[loc[1]:]) // `[IDX] = f`
		}
		left := depth
		if reElemCall.MatchString(initText(src)) {
			left--
		}
		for _, el := range e.expandElems([][]initTok{src}, depth, budget) {
			if loc := reElemDesig.FindStringIndex(initText(el)); loc != nil {
				el = trimToks(el[loc[1]:]) // マクロの中の `[IDX] = f`
			}
			if len(el) > 1 && el[0].ch == '{' && el[len(el)-1].ch == '}' {
				out = append(out, e.tokFuncs(splitElems(el[1:len(el)-1]), left, nest+1, budget)...)
				continue
			}
			fn := strings.TrimSpace(reCast.ReplaceAllString(strings.TrimSpace(initText(el)), ""))
			fn = strings.TrimSpace(strings.TrimPrefix(fn, "&"))
			if len(el) == 0 || !reIdent.MatchString(fn) || fn == "NULL" || fn == "nullptr" {
				continue
			}
			out = append(out, initElem{text: fn, line: el[0].line})
		}
	}
	return out
}

// initFuncsAt は line 行の col 文字目より後ろの `= { ... }` に並ぶ関数の名前を返す。
func (e *Engine) initFuncsAt(lines []string, line, col int) []initElem {
	end := line - 1 + initializerMaxLines
	if end > len(lines) {
		end = len(lines)
	}
	part := append([]string(nil), lines[line-1:end]...)
	if col > len(part[0]) {
		return nil
	}
	part[0] = part[0][col:]
	toks, ok := initializerTokens(part, 1)
	if !ok {
		return nil
	}
	budget := macroRowBytes
	fns := e.tokFuncs(splitElems(toks), macroRowDepth, 0, &budget)
	for i := range fns {
		fns[i].line += line - 1
	}
	return fns
}

// arrayStores は配列 name（member なら構造体のメンバー）の要素に関数を入れている所を返す:
// `name[] = { f, g }`、`.name = { f, g }`、`name[i] = f`。
func (e *Engine) arrayStores(ctx context.Context, name, scope string, member bool) ([]arrayStore, bool, error) {
	sites, _, truncated, err := search.FindRefSites(ctx, search.RefQuery{
		Word: name, Root: e.Root, Scope: scope, Limit: targetsSiteLimit,
	})
	if err != nil {
		return nil, false, err
	}
	head := `(?:^|[^\w.>])`
	if member {
		head = `(?:\.|->)\s*`
	}
	q := regexp.QuoteMeta(name)
	// 配列の関数ポインタの宣言 `int (*tbl[2])(int) = {` は、名前と = の間に ) と引数がある
	reInit := regexp.MustCompile(head + `(` + q + `)` + subsPat + `\s*(?:\)\s*\([^=;{]*\)\s*)?=\s*(?:\{|$)`)
	if !member {
		reInit = regexp.MustCompile(`(?:^|[^\w.>]|\(\s*\*\s*)(` + q + `)` + subsPat + `\s*(?:\)\s*\([^=;{]*\)\s*)?(?:__\w+(?:\([^)]*\))?\s*)*=\s*(?:\{|$)`)
	}
	reSet := regexp.MustCompile(head + q + `(?:\s*\[[^\[\]]*\])+\s*=\s*(?:\([^()]*\)\s*)?&?\s*([A-Za-z_]\w*)\s*(?:[,;)]|$)`)
	var out []arrayStore
	seen := map[string]bool{}
	for _, s := range sites {
		lines, err := e.tableLines(s.File)
		if err != nil || s.CallLine < 1 || s.CallLine > len(lines) {
			continue
		}
		code := search.CodeLines(lines)
		if s.CallLine > len(code) {
			continue
		}
		l := code[s.CallLine-1]
		add := func(fn string, line int) {
			key := s.File + ":" + strconv.Itoa(line) + ":" + fn
			if seen[key] || fn == "NULL" || fn == "nullptr" {
				return
			}
			seen[key] = true
			at := Loc{File: e.Rel(s.File), Line: line}
			if hl, ok := e.xmacroAt(s.File, line, fn); ok {
				at = hl
			}
			out = append(out, arrayStore{fn: fn, at: at, site: s})
		}
		if m := reInit.FindStringSubmatchIndex(l); m != nil {
			for _, el := range e.initFuncsAt(lines, s.CallLine, m[3]) {
				add(el.text, el.line)
			}
		}
		for _, m := range reSet.FindAllStringSubmatch(l, -1) {
			add(m[1], s.CallLine)
		}
	}
	return out, truncated, nil
}

// staticVarFile は、file から見える変数 name が file の中の static なら file を返す（違えば空）。
// 同じ名前の static の表がいくつものファイルにあっても、呼べるのは自分のファイルの表だけ。
func (e *Engine) staticVarFile(ctx context.Context, name, absFile string) string {
	if absFile == "" || isHeader(e.Rel(absFile)) {
		return "" // ヘッダーの static は、取り込んだファイルからも使える
	}
	lines, err := search.CachedLines(absFile)
	if err != nil {
		return ""
	}
	for _, h := range e.indexDefs(ctx, name) {
		if !exactFile(e.Abs(h.File), absFile) {
			continue
		}
		if h.Line >= 1 && h.Line <= len(lines) && reStaticWord.MatchString(lines[h.Line-1]) {
			return absFile
		}
	}
	return ""
}

// inlineTable は、型 owner の定義と一緒に宣言した表（`static const struct { ... } tbl[] = {`）の
// 変数の名前と、`=` のある行を返す。
func (e *Engine) inlineTable(owner string) (name, absFile string, line int) {
	hits, err := search.CtagsFindDefinitions(owner, e.Root)
	if err != nil {
		return "", "", 0
	}
	for _, h := range hits {
		if h.Kind != "struct" && h.Kind != "union" {
			continue
		}
		lines, err := search.CachedLines(e.Abs(h.File))
		if err != nil {
			continue
		}
		code := search.CodeLines(lines)
		depth, opened := 0, false
		for i := h.Line; i >= 1 && i <= len(code) && i < h.Line+initializerMaxLines; i++ {
			l := code[i-1]
			for k := 0; k < len(l); k++ {
				switch l[k] {
				case ';':
					if !opened {
						return "", "", 0
					}
				case '{':
					depth++
					opened = true
				case '}':
					depth--
				}
				if opened && depth == 0 {
					if m := reInlineDecl.FindStringSubmatch(l[k+1:]); m != nil {
						return m[1], e.Abs(h.File), i
					}
					i, k = len(code), len(l) // この定義には表が付いていない
				}
			}
		}
	}
	return "", "", 0
}

// arrayOwner は配列のメンバー member に関数を入れている所 s の、持ち主の型（辿れなければ空）。
func (e *Engine) arrayOwner(s search.CallSite, member string, declOwner map[string]string) string {
	re := regexp.MustCompile(`([A-Za-z_]\w*` + subsPat + `(?:\s*(?:->|\.)\s*[A-Za-z_]\w*` + subsPat + `)*)\s*(?:->|\.)\s*` +
		regexp.QuoteMeta(member) + subsPat + `\s*=`)
	return e.siteOwner(s, member, re, declOwner)
}

var rePtrArrayDecl = regexp.MustCompile(`\(\s*\*\s*(?:const\s+)?([A-Za-z_]\w*)(?:\s*\[[^\[\]]*\])+\s*\)\s*\([^=;{]*\)\s*=`)

// ptrArrayDecl は、line 行を含む初期化子が `int (*tbl[2])(int) = {` の形の宣言なら、その名前を返す。
func ptrArrayDecl(absFile string, line int) string {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	d := declAbove(lines, line)
	if d == 0 {
		return ""
	}
	if m := rePtrArrayDecl.FindStringSubmatch(lines[d-1]); m != nil {
		return m[1]
	}
	return ""
}

var reInlineDecl = regexp.MustCompile(`^\s*(?:const\s+)?([A-Za-z_]\w*)\s*(?:\[[^\]]*\]\s*)*(?:__\w+(?:\([^)]*\))?\s*)*=`)

// copiedTargets は、ローカル変数 name に入れた値が配列の要素・構造体のメンバー・関数の外の
// 関数ポインタの変数（`f = tbl[i];`、`f = ops[i].parse;`、`f = hook;`）のとき、そこに
// 入っている関数を返す。
func (e *Engine) copiedTargets(ctx context.Context, absFile string, sc funcScope, name string) []string {
	if sc.start == 0 {
		return nil
	}
	body := strings.Join(search.CodeLines(sc.lines)[sc.start-1:sc.end], "\n")
	var out []string
	seen := map[string]bool{}
	add := func(fns ...string) {
		for _, fn := range fns {
			if !seen[fn] && len(e.linkageOf(ctx, fn).defs) > 0 {
				seen[fn] = true
				out = append(out, fn)
			}
		}
	}
	for _, m := range assignRe(name).FindAllStringSubmatchIndex(body, -1) {
		rhs := strings.TrimSpace(body[m[2]:m[3]])
		rhs = strings.TrimSpace(reCast.ReplaceAllString(rhs, ""))
		line := sc.start + strings.Count(body[:m[2]], "\n")
		chain := splitChain(rhs)
		if len(chain) == 0 || strings.HasPrefix(rhs, "&") || strings.HasPrefix(rhs, "*") {
			continue
		}
		last := chain[len(chain)-1]
		if len(chain) == 1 {
			switch {
			case last == name:
			case sc.isLocal(last):
				if strings.Contains(rhs, "[") { // 関数の中で宣言した表
					fns, _ := e.pointerTargets(ctx, sc, last)
					add(fns...)
				}
			case e.isPtrVar(ctx, last):
				if ts, _, err := e.ptrVarTargets(ctx, last, e.Root, absFile, false); err == nil {
					for _, t := range ts {
						add(t.Func)
					}
				}
			}
			continue
		}
		owner, ok, _ := e.chainStruct(absFile, line, chain[:len(chain)-1])
		if !ok {
			if owner = e.uniqueOwner(last); owner == "" {
				continue // 型が分からなければ、同じ名前の別のメンバーを並べない
			}
		}
		// `f = ops[i].parse` の ops が関数の外の表なら、その表の中身だけ
		table := ""
		if len(chain) == 2 && !sc.isLocal(chain[0]) && !strings.Contains(rhs, "->") {
			table = chain[0]
		}
		t, err := e.Targets(ctx, TargetsOptions{Member: last, Struct: owner, table: table, noDefs: true})
		if err != nil {
			continue
		}
		for _, x := range t.Targets {
			add(x.Func)
		}
	}
	return out
}
