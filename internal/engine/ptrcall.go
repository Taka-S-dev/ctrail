package engine

import (
	"context"
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 関数ポインタの表の宣言（`static const struct ops x = {`、`DEFINE_SCHED_CLASS(fair) = {`）から
// 型と表の名前を読む。マクロで宣言した表は、マクロの本体に引数を入れて読む。
// callers・targets・callees が同じ決め方で表の型と名前を引く。

// tableDecl は declLine 行から始まる表の宣言の型（struct の名前）と、表の変数の名前を返す。
// `DEFINE_SCHED_CLASS(fair) = {` のようにマクロで宣言した表は、マクロの本体の引数を
// 置き換え、## をつないで読む（`const struct sched_class fair_sched_class`）。
func (e *Engine) tableDecl(absFile string, declLine int) (owner, name string) {
	lines, err := search.CachedLines(absFile)
	if err != nil || declLine < 1 || declLine > len(lines) {
		return "", ""
	}
	decl := lines[declLine-1]
	// 宣言が `= {` の前で折り返されていることがある
	if !strings.Contains(decl, "=") && declLine < len(lines) {
		decl += " " + lines[declLine]
	}
	decl = strings.TrimSpace(strings.SplitN(decl, "{", 2)[0])
	if m := reInitDecl.FindStringSubmatch(stripAttrs(decl)); m != nil && !reMacroDecl.MatchString(decl) {
		if o, ok := search.ResolveStructName(e.Root, m[1]); ok {
			return o, m[2]
		}
		return "", m[2]
	}
	m := reMacroDecl.FindStringSubmatch(decl)
	if m == nil {
		return "", ""
	}
	body, ok := e.expandDeclMacro(m[1], m[2])
	if !ok {
		return "", ""
	}
	if d := reInitDecl.FindStringSubmatch(stripAttrs(body) + " ="); d != nil {
		if o, ok := search.ResolveStructName(e.Root, d[1]); ok {
			return o, d[2]
		}
		return "", d[2]
	}
	return "", ""
}

// reMacroDecl は表をマクロで宣言する行（`DEFINE_SCHED_CLASS(fair) =`）のマクロの名前と引数。
var reMacroDecl = regexp.MustCompile(`^(?:static\s+)?([A-Za-z_]\w*)\s*\(([^()]*)\)\s*=\s*\{?\s*$`)

// expandDeclMacro は関数形のマクロ name を引数 args（カンマ区切り）で 1 段だけ展開した本体を返す。
func (e *Engine) expandDeclMacro(name, args string) (string, bool) {
	for _, h := range e.indexDefs(context.Background(), name) {
		if h.Kind != "define" {
			continue
		}
		d, ok := macroAt(e.Abs(h.File), h.Line)
		if !ok || d.Name != name {
			continue
		}
		vals := splitMacroArgs(args)
		if len(vals) != len(d.Params) {
			continue
		}
		body, ok := substMacroArgs(d.Body, d.Params, vals)
		if !ok {
			return "", false
		}
		body = regexp.MustCompile(`\s*##\s*`).ReplaceAllString(body, "")
		return strings.TrimSpace(body), true
	}
	return "", false
}

var reMacroWord = regexp.MustCompile(`#?\b[A-Za-z_]\w*\b`)

// substMacroArgs は本体の引数を vals に置き換える。全部の引数を 1 回の走査で置き換えるので、
// 入れた値の中にある別の引数の名前は置き換えない（1 つずつ置き換えると、そのたびに膨らむ）。
// macroRowBytes を超えたら false。
func substMacroArgs(body string, params, vals []string) (string, bool) {
	val := map[string]string{}
	for i, p := range params {
		val[p] = strings.TrimSpace(vals[i])
	}
	var b strings.Builder
	last := 0
	for _, m := range reMacroWord.FindAllStringIndex(body, -1) {
		w := body[m[0]:m[1]]
		v, ok := val[strings.TrimPrefix(w, "#")]
		if !ok {
			continue
		}
		if b.Len()+m[0]-last+len(v)+2 > macroRowBytes {
			return "", false
		}
		b.WriteString(body[last:m[0]])
		if strings.HasPrefix(w, "#") && (m[0] == 0 || body[m[0]-1] != '#') {
			b.WriteString(`"` + v + `"`) // #name は文字列にする
		} else {
			if strings.HasPrefix(w, "#") {
				b.WriteByte('#') // `x##name` の 2 つ目の #
			}
			b.WriteString(v)
		}
		last = m[1]
	}
	if b.Len()+len(body)-last > macroRowBytes {
		return "", false
	}
	b.WriteString(body[last:])
	return b.String(), true
}

// splitMacroArgs はマクロの引数を、括弧と文字列の外のカンマで分ける。
func splitMacroArgs(args string) []string {
	toks := make([]initTok, len(args))
	for i := 0; i < len(args); i++ {
		toks[i].ch = args[i]
	}
	var out []string
	for _, el := range splitElems(toks) {
		out = append(out, initText(el))
	}
	return out
}

// declAbove は callLine 行を含むファイルスコープの宣言（表の初期化子）が始まる行を返す。
// 上へ、行の頭に空白の無い行（`static const struct ops x = {`、`DEFINE_X(a) = {`）まで戻る。
// 前の宣言の閉じ（`};`）やプリプロセッサの行に当たったら 0。
func declAbove(lines []string, callLine int) int {
	for i := callLine; i >= 1 && i > callLine-initializerMaxLines; i-- {
		l := lines[i-1]
		if l == "" || l[0] == ' ' || l[0] == '\t' {
			continue
		}
		switch l[0] {
		case '#', '/', '*':
			continue
		case '}':
			if i == callLine {
				continue
			}
			return 0
		}
		return i
	}
	return 0
}

// declAboveIn は declAbove をファイルで引く。
func declAboveIn(absFile string, callLine int) int {
	lines, err := search.CachedLines(absFile)
	if err != nil || callLine < 1 || callLine > len(lines) {
		return 0
	}
	return declAbove(lines, callLine)
}

// siteTableLine はファイルスコープで関数を入れている行 s の、表の宣言の行を返す（分からなければ 0）。
func siteTableLine(s search.CallSite) int {
	if s.Table && s.Line > 0 {
		return s.Line
	}
	return declAboveIn(s.File, s.CallLine)
}

// namedReceiver は、file の line 行の `.member(` の呼び出しの受け手が、関数の外で宣言された
// 名前の付いた表（`idle_sched_class.pick_task(rq)`）なら、その名前を返す。その呼び出しは
// その表の中身しか呼ばない。受け手が関数の引数やローカル変数なら空。
func namedReceiver(absFile string, line int, recv, member string) string {
	recv = strings.TrimSpace(reSubscript.ReplaceAllString(recv, ""))
	if !reIdent.MatchString(recv) {
		return ""
	}
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	code := search.CodeLines(lines)
	re := regexp.MustCompile(`(?:^|[^\w.>])` + regexp.QuoteMeta(recv) + subsPat + `\s*\.\s*` + regexp.QuoteMeta(member) + subsPat + `\s*\)?\s*\(`)
	if !re.MatchString(code[line-1]) {
		return ""
	}
	if scopeAt(absFile, line).isLocal(recv) {
		return ""
	}
	return recv
}

// siteTableName は関数を入れている行 s が、どの名前の表（またはどの変数のメンバー）に
// 入れているかを返す（分からなければ空）。
func (e *Engine) siteTableName(s search.CallSite, reOwnerExpr *regexp.Regexp) string {
	if !s.Table && s.Func != "" {
		// 関数の中の代入（`idle.pick = f`）なら左辺の変数
		if m := reOwnerExpr.FindStringSubmatch(s.Text); m != nil {
			if chain := splitChain(m[1]); len(chain) == 1 {
				return chain[0]
			}
		}
		return ""
	}
	if s.Table && s.Func != "" {
		return s.Func
	}
	_, name := e.tableDecl(s.File, siteTableLine(s))
	return name
}
