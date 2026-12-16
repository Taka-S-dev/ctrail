package engine

import (
	"context"
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 関数の中の関数ポインタ（`int (*fp)(int) = f; ... fp(x);`、`handler_t cb = on_event;`）。
// 呼び出しの名前は変数なので、定義を引いても見つからず、マクロと同じ扱いで落ちていた。
// 同じ関数の中で、その名前に入れている関数を集めて行き先にする。名前が関数の引数で、
// 中で入れている所が無ければ、行き先は呼び出し元が渡す値で決まる（何番目の引数か）。

// funcScope は呼び出し先を調べる関数の範囲（1 回だけ求めて使い回す）。
type funcScope struct {
	lines      []string
	start, end int
}

// scopeAt は file の line 行を含む関数の範囲を返す（無ければ start が 0）。
func scopeAt(absFile string, line int) funcScope {
	lines, err := search.CachedLines(absFile)
	if err != nil {
		return funcScope{}
	}
	sc := funcScope{lines: lines}
	for _, fr := range search.CachedFunctionRanges(absFile) {
		if fr.Start <= line && line <= fr.End {
			sc.start, sc.end = fr.Start, fr.End
		}
	}
	return sc
}

// isLocal は name がこの関数の引数か、中で宣言した変数か。C では、その名前は外の
// 同名の関数を隠すので、定義を引いてはいけない（Linux の `func(info)` が
// bpf/verifier.c の static な func に結び付いていた）。
func (sc funcScope) isLocal(name string) bool {
	return newLocalMatcher(name).in(sc)
}

// localMatcher は、名前がある関数の引数かローカル変数かを、何度も確かめるためのもの
// （正規表現を名前ごとに1回だけ作る。呼び出し元の一覧では、行の数だけ確かめる）。
type localMatcher struct {
	name   string
	reDecl *regexp.Regexp
}

func newLocalMatcher(name string) localMatcher {
	return localMatcher{name: name, reDecl: localDeclRe(name)}
}

// localDeclRe は関数の中で name を宣言する行（`int x = 1;`、`struct s *x;`、`int (*x)(int)`）。
// 型の語の位置に文（`return x;`、`goto x;`、`else x;`）が来るものは宣言ではないので、
// 型の語を捕まえて isDeclLine で外す。関数ポインタの宣言も前に型の語が要る: 型の無い
// `(*hook)(x);` は関数の外の変数を通す呼び出しで、宣言ではない。
func localDeclRe(name string) *regexp.Regexp {
	q := regexp.QuoteMeta(name)
	return regexp.MustCompile(`^\s*(?:(?:const|static|volatile|register|struct|union|enum)\s+)*([A-Za-z_]\w*)(?:[\s\*]*\(\s*\*\s*` + q + `\s*\)\s*\(|[\s\*]+` + q + `\s*(?:=|;|,|\[))`)
}

var stmtWords = map[string]bool{"return": true, "goto": true, "else": true, "case": true, "sizeof": true, "do": true, "break": true, "continue": true,
	"if": true, "while": true, "for": true, "switch": true}

// isDeclLine は line が re（localDeclRe）の宣言か。
func isDeclLine(re *regexp.Regexp, line string) bool {
	m := re.FindStringSubmatch(line)
	return m != nil && !stmtWords[m[1]]
}

func (m localMatcher) in(sc funcScope) bool {
	if sc.start == 0 {
		return false
	}
	if paramIndex(sc.lines, sc.start, m.name) > 0 {
		return true
	}
	for i := sc.start; i <= sc.end && i <= len(sc.lines); i++ {
		l := sc.lines[i-1]
		if strings.Contains(l, m.name) && isDeclLine(m.reDecl, l) {
			return true
		}
	}
	return false
}

// pointerTargets は関数の中で name に入れている関数の名前を返す。入れている所が無く、
// name が関数の引数なら、param に 1 始まりの番号を返す。
func (e *Engine) pointerTargets(ctx context.Context, sc funcScope, name string) (targets []string, param int) {
	if sc.start == 0 {
		return nil, 0
	}
	// 宣言（`(*fp)(...) = f`、`T fp = f`）と代入（`fp = f;`、`fp = c ? f : g;`）の右辺
	seen := map[string]bool{}
	// コメントの中の `fp = oldh;` は入れている所ではない
	body := strings.Join(search.CodeLines(sc.lines)[sc.start-1:sc.end], "\n")
	for _, m := range assignRe(name).FindAllStringSubmatch(body, -1) {
		rhs := m[1]
		for _, loc := range reFlag.FindAllStringIndex(rhs, -1) {
			id := rhs[loc[0]:loc[1]]
			if seen[id] || id == name || id == "NULL" {
				continue
			}
			// 呼んでいる関数（`cb = get_callback(s)`）は入れる値ではなく、値を返す関数。
			// メンバーの名前（`s->info_callback`）も関数ではない
			after := strings.TrimLeft(rhs[loc[1]:], " \t")
			before := strings.TrimRight(rhs[:loc[0]], " \t")
			if strings.HasPrefix(after, "(") || strings.HasSuffix(before, ".") || strings.HasSuffix(before, "->") {
				continue
			}
			seen[id] = true
			if l := e.linkageOf(ctx, id); len(l.defs) > 0 {
				targets = append(targets, id)
			}
		}
	}
	if len(targets) > 0 {
		return targets, 0
	}
	return nil, paramIndex(sc.lines, sc.start, name)
}

var reSigName = regexp.MustCompile(`([A-Za-z_]\w*)\s*\(`)

// sigParen は関数のシグネチャ s の、関数の名前の直後の ( の位置を返す（無ければ -1）。
// 前にある属性（`__printf(1, 2)`、`__attribute__((x))`）と、戻り値の型を作るマクロ
// （`STACK_OF(X509) *f(`）の括弧は飛ばす。__ で始まる名前は属性とみなして飛ばすが、
// ほかに名前が無ければ、型の後ろ（`*__kthread_create_on_node(`）にある最後の __ の名前を使う
// （`static __printf(4, 0)` の __printf も型の後ろに見えるので、最後のもの）。
func sigParen(s string) int {
	under := -1
	for _, loc := range reSigName.FindAllStringSubmatchIndex(s, -1) {
		name := s[loc[2]:loc[3]]
		if strings.HasPrefix(name, "__") {
			if name != "__attribute__" {
				if before := strings.TrimRight(s[:loc[2]], " 	"); before != "" {
					if c := before[len(before)-1]; c == '*' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
						under = loc[1] - 1
					}
				}
			}
			continue
		}
		if cKeyword[name] {
			continue
		}
		if _, ok := search.MacroMisread(name, s[loc[2]:], nil); ok {
			continue
		}
		return loc[1] - 1
	}
	return under
}

// paramIndex は start 行から始まる関数の引数のうち、name が何番目か（1 始まり、無ければ 0）。
func paramIndex(lines []string, start int, name string) int {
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
	if !strings.Contains(s, name) {
		return 0
	}
	// 名前の直後の ( から対応する ) までが引数の並び。関数ポインタを返す関数は扱わない
	open := sigParen(s)
	if open < 0 {
		return 0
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
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	for i, a := range args {
		if re.MatchString(a) {
			return i + 1
		}
	}
	return 0
}

// declLine は name の宣言の行を返す（引数ならシグネチャの中の行、ローカルなら本体の中の
// 最初の宣言）。見つからなければ 0。
func (sc funcScope) declLine(name string) (line int, param bool) {
	if sc.start == 0 {
		return 0, false
	}
	q := regexp.QuoteMeta(name)
	reWord := regexp.MustCompile(`\b` + q + `\b`)
	if paramIndex(sc.lines, sc.start, name) > 0 {
		for i := sc.start; i <= sc.end && i < sc.start+20; i++ {
			l := sc.lines[i-1]
			if j := strings.Index(l, "{"); j >= 0 {
				l = l[:j]
			}
			if reWord.MatchString(l) {
				return i, true
			}
			if strings.Contains(sc.lines[i-1], "{") {
				break
			}
		}
	}
	reDecl := localDeclRe(name)
	for i := sc.start; i <= sc.end; i++ {
		if isDeclLine(reDecl, sc.lines[i-1]) {
			return i, false
		}
	}
	return 0, false
}

// visibleDecl は line 行で見えている name の宣言の行を返す。引数なら param。ローカル変数は、
// line より前にあって、その塊がまだ閉じていない宣言のうち最後のもの（後ろの宣言や、
// 閉じた隣の塊の宣言は、その行からは見えない）。無ければ 0。
func (sc funcScope) visibleDecl(name string, line int) (decl int, param bool) {
	if sc.start == 0 {
		return 0, false
	}
	reDecl := localDeclRe(name)
	code := search.CodeLines(sc.lines)
	type seen struct{ line, depth int }
	var open []seen
	depth := 0
	for i := sc.start; i <= sc.end && i <= len(code) && i <= line; i++ {
		l := code[i-1]
		if isDeclLine(reDecl, sc.lines[i-1]) && depth > 0 {
			// 宣言の行そのものを聞かれたら、その宣言が答え（同じ行の } で閉じる前に返す）
			if i == line {
				return i, false
			}
			open = append(open, seen{i, depth})
		}
		for _, c := range l {
			switch c {
			case '{':
				depth++
			case '}':
				depth--
				for len(open) > 0 && open[len(open)-1].depth > depth {
					open = open[:len(open)-1]
				}
			}
		}
	}
	if len(open) > 0 {
		return open[len(open)-1].line, false
	}
	if d, p := sc.declLine(name); p {
		return d, true
	}
	return 0, false
}

// localCallLines は lo〜hi 行（関数の本体の中）で name を呼んでいる行を全部返す
// （`name(...)`、`(*name)(...)`。宣言の行は除く）。
func localCallLines(sc funcScope, lo, hi int, name string) []int {
	if lo == 0 || sc.start == 0 {
		return nil
	}
	code := search.CodeLines(sc.lines)
	// シグネチャ（引数の `void (*cb)(int)`）は呼び出しではないので、本体の { から見る
	for i := sc.start; i <= sc.end && i <= len(code); i++ {
		if strings.Contains(code[i-1], "{") {
			if i > lo {
				lo = i
			}
			break
		}
	}
	reCall := ptrVarCallRe(name)
	reDecl := localDeclRe(name)
	var out []int
	for i := lo; i <= hi && i <= len(code); i++ {
		if reCall.MatchString(code[i-1]) && !isDeclLine(reDecl, code[i-1]) {
			out = append(out, i)
		}
	}
	return out
}

// derefCalls は lo〜hi 行の `(*name)(...)` の呼び出しのうち、have に無い名前を返す
// （走査器は `名前(` の形しか拾わない）。名前ごとに最初の行だけ。
func (e *Engine) derefCalls(ctx context.Context, sc funcScope, lo, hi int, have []Callee) []Callee {
	if lo == 0 || sc.start == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, c := range have {
		seen[c.Name] = true
	}
	code := search.CodeLines(sc.lines)
	var out []Callee
	for i := lo; i <= hi && i <= len(code); i++ {
		for _, m := range reDerefCall.FindAllStringSubmatch(code[i-1], -1) {
			n := m[1]
			if seen[n] || isDeclLine(localDeclRe(n), code[i-1]) {
				continue
			}
			seen[n] = true
			out = append(out, Callee{Name: n, CallLine: i, Text: strings.TrimSpace(sc.lines[i-1]), Confidence: "low"})
		}
	}
	return out
}

// pointerSources は関数の中で name に入れている値のうち、関数の名前ではないものの出どころを
// 返す: 関数の戻り値（`cb = get_callback(s)` → "the return value of get_callback"）と、
// 構造体のメンバー（`cb = s->info_callback` → "s->info_callback"）。
func pointerSources(sc funcScope, name string) []string {
	if sc.start == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	body := strings.Join(search.CodeLines(sc.lines)[sc.start-1:sc.end], "\n")
	for _, m := range assignRe(name).FindAllStringSubmatch(body, -1) {
		rhs := strings.TrimSpace(reCast.ReplaceAllString(strings.TrimSpace(m[1]), ""))
		src := ""
		if c := reCallHead.FindStringSubmatch(rhs); c != nil && !cKeyword[c[1]] {
			src = "the return value of " + c[1]
		} else if chain := splitChain(rhs); len(chain) > 1 {
			src = strings.Join(strings.Fields(rhs), "")
		}
		if src != "" && !seen[src] {
			seen[src] = true
			out = append(out, src)
		}
	}
	return out
}

// reCallHead は式が関数の呼び出しで始まるか（`get_callback(s)`）。
var reCallHead = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\(`)

// assignRe は name に値を入れる所（宣言 `(*fp)(...) = f`、`T fp = f`、代入 `fp = f;`）の右辺。
func assignRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^\w.>])` + regexp.QuoteMeta(name) + subsPat + `\s*\)?\s*(?:\([^()]*\))?\s*=([^=][^;]*);`)
}
