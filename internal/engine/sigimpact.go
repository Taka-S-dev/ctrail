package engine

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// `impact --signature F`: F の引数や戻り値の型を変えるときに、書き直す必要がある所を
// 全部並べる。呼び出し元を上へは辿らない（それは普通の impact）。
//
//   - 定義と、宣言（ヘッダーと .c のプロトタイプ、extern）
//   - 呼び出し（行ごと、その行で渡している引数の数）
//   - F を入れる所（関数ポインタの表、代入、引数として渡す所）。入れ先の型も合わせる
//   - F と同じ型の関数ポインタ（typedef、struct のメンバー、変数）
//   - F を呼ぶマクロと、F の名前を別のものに置き換えるマクロ

// SigSite は書き直す候補の 1 か所。
type SigSite struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Func string `json:"func,omitempty"` // 囲む関数（表なら表の名前）
	Text string `json:"text"`
	// Args は呼び出しで渡している引数の数（読めなければ -1）
	Args int `json:"args,omitempty"`
	// How は F を入れる所での使い方（table / stores / passes / returns / takes the address of / uses）
	How  string `json:"how,omitempty"`
	Name string `json:"name,omitempty"` // マクロ・関数ポインタの名前
	Kind string `json:"kind,omitempty"` // 関数ポインタ: typedef / member or variable
	// Into は F を入れる先（表の struct.member、代入の左辺の名前）。分かったときだけ
	Into string `json:"into,omitempty"`
	// Holds は、この関数ポインタに F を入れている所が見つかったこと（必ず型を合わせる）
	Holds bool  `json:"holds,omitempty"`
	Cond  *Cond `json:"cond,omitempty"`
	// Uses はマクロの名前を使っている所の数（Macros の行。F を間接に呼ぶ所の数の目安）
	Uses int `json:"uses,omitempty"`
}

// SigImpactResult は impact --signature の答え。
type SigImpactResult struct {
	Func      string    `json:"func"`
	Signature string    `json:"signature,omitempty"` // 定義のシグネチャ
	Type      string    `json:"type,omitempty"`      // 比べるときに使う型（名前を落とした形）
	Params    int       `json:"params"`
	Variadic  bool      `json:"variadic,omitempty"`
	Defs      []SigSite `json:"defs"`
	Decls     []SigSite `json:"decls"`
	Calls     []SigSite `json:"calls"`
	Stores    []SigSite `json:"stores"`
	Pointers  []SigSite `json:"pointers"`
	Macros    []SigSite `json:"macros"`
	// Through は F を入れた表のメンバーを通して呼ぶ所（Into はそのメンバー）。引数を書き直す
	// 必要がある。ThroughUnsure は受け手の型が読めずに数えなかった呼び出しの数
	Through       []SigSite `json:"through"`
	ThroughUnsure int       `json:"through_unsure,omitempty"`
	// ArgCounts は呼び出しで見た引数の数ごとの呼び出しの数
	ArgCounts map[string]int `json:"arg_counts,omitempty"`
	Truncated bool           `json:"truncated,omitempty"`
	Hint      string         `json:"hint,omitempty"`
}

// Total は書き直す候補の数（定義を含む）。
func (r SigImpactResult) Total() int {
	return len(r.Defs) + len(r.Decls) + len(r.Calls) + len(r.Through) + len(r.Stores) + len(r.Pointers) + len(r.Macros)
}

const sigRefLimit = 5000

// SignatureImpact は F のシグネチャを変えるときに直す所を並べる。
func (e *Engine) SignatureImpact(ctx context.Context, word, dir string) (SigImpactResult, error) {
	res := SigImpactResult{Func: word, Defs: []SigSite{}, Decls: []SigSite{}, Calls: []SigSite{}, Stores: []SigSite{}, Pointers: []SigSite{}, Macros: []SigSite{}, Through: []SigSite{}}
	name, _ := splitQualified(word)
	if !reIdentifier.MatchString(name) {
		return res, errors.New("pass a function name")
	}
	res.Func = name
	scope, err := e.Dir(dir)
	if err != nil {
		return res, err
	}
	def, err := e.Definition(ctx, word, "", dir)
	if err != nil {
		return res, err
	}
	seen := map[string]bool{}
	key := func(file string, line int) string { return search.FileKey(file) + ":" + strconv.Itoa(line) }
	var sig sigType
	for _, h := range def.Hits {
		abs := e.Abs(h.File)
		switch h.Kind {
		case "func":
			s, _ := signatureAt(abs, h.Line, "func")
			if res.Signature == "" {
				res.Signature = s
				sig, _ = parseSignature(s, name)
			}
			res.Defs = append(res.Defs, SigSite{File: e.Rel(abs), Line: h.Line, Text: s})
			seen[key(e.Rel(abs), h.Line)] = true
		case "define":
			// F の名前そのものを置き換えるマクロ（テスト用に関数ポインタへ差し替える、など）
			s, _ := signatureAt(abs, h.Line, "define")
			res.Macros = append(res.Macros, SigSite{File: e.Rel(abs), Line: h.Line, Name: name, Text: s, How: "redefines " + name})
			seen[key(e.Rel(abs), h.Line)] = true
		}
	}
	if sig.ok {
		res.Type = sig.String()
		res.Params = len(sig.params)
		res.Variadic = sig.variadic
	}

	sites, _, truncated, err := search.FindRefSites(ctx, search.RefQuery{Word: name, Root: e.Root, Scope: scope, Limit: sigRefLimit})
	if err != nil {
		return res, err
	}
	res.Truncated = truncated
	reCall := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*\(`)
	counts := map[string]int{}
	for _, s := range sites {
		rel := e.Rel(s.File)
		if seen[key(rel, s.CallLine)] {
			continue
		}
		seen[key(rel, s.CallLine)] = true
		abs := e.Abs(s.File)
		lines, err := search.CachedLines(abs)
		if err != nil || s.CallLine < 1 || s.CallLine > len(lines) {
			continue
		}
		// 名前を書き出すだけの行（EXPORT_SYMBOL(f);）は、型が変わっても直さない。呼び出しでも
		// 関数ポインタに入れる所でもない（callers と同じ決まり）
		if s.Func == "" && (exportMacro(s.Text, name) != "" || exportsOther(s.Text, name)) {
			continue
		}
		code := stripCommentsKeepQuotes(lines[s.CallLine-1])
		site := SigSite{File: rel, Line: s.CallLine, Func: s.Func, Text: strings.TrimSpace(s.Text)}
		if m, ok := defineAround(lines, s.CallLine); ok {
			site.Name = m
			site.How = "uses " + name
			if reCall.MatchString(code) {
				site.How = "calls " + name
			}
			res.Macros = append(res.Macros, site)
			continue
		}
		if loc := reCall.FindStringIndex(code); loc != nil {
			if isDeclaration(code[:loc[0]], lines, s.CallLine, s.Func == "") {
				res.Decls = append(res.Decls, site)
				continue
			}
			site.Args = -1
			if args, ok := callArgs(abs, s.CallLine, name); ok {
				site.Args = len(args)
				counts[strconv.Itoa(len(args))]++
			} else {
				counts["?"]++
			}
			res.Calls = append(res.Calls, site)
			continue
		}
		switch {
		case s.Table:
			site.How = "table"
			if slot, ok := e.tableSlot(abs, s.Line, s.CallLine, name); ok {
				site.Into = slot.Struct + "." + slot.Member
			}
		default:
			site.How = useVerb(e.codeLine(s.File, s.CallLine, s.Text), name)
			if m := reStoreInto.FindStringSubmatch(code); m != nil && m[2] == name {
				site.Into = m[1]
			}
		}
		res.Stores = append(res.Stores, site)
	}
	if len(counts) > 0 {
		res.ArgCounts = counts
	}
	if sig.ok {
		res.Pointers = e.matchingPointers(ctx, scope, sig, map[string]bool{}, key)
	}
	e.sigThrough(ctx, &res)
	e.sigMacroUses(ctx, res.Macros)
	for _, xs := range [][]SigSite{res.Decls, res.Calls, res.Through, res.Stores, res.Pointers, res.Macros} {
		sortSigSites(xs)
	}
	// F を入れている先の関数ポインタを先に出す（同じ型というだけのものより必ず直す）
	into := map[string]bool{}
	for _, x := range res.Stores {
		if x.Into != "" {
			_, m, _ := strings.Cut(x.Into, ".")
			if m == "" {
				m = x.Into
			}
			into[m] = true
		}
	}
	for i := range res.Pointers {
		res.Pointers[i].Holds = into[res.Pointers[i].Name]
	}
	// typedef で宣言した入れ先があれば、その typedef も必ず直す
	viaTypedef := map[string]bool{}
	for _, p := range res.Pointers {
		if td, ok := strings.CutPrefix(p.Kind, "member or variable of type "); ok && p.Holds {
			viaTypedef[td] = true
		}
	}
	for i := range res.Pointers {
		if res.Pointers[i].Kind == "typedef" && viaTypedef[res.Pointers[i].Name] {
			res.Pointers[i].Holds = true
		}
	}
	sort.SliceStable(res.Pointers, func(i, j int) bool { return res.Pointers[i].Holds && !res.Pointers[j].Holds })
	locs := []Loc{}
	all := [][]SigSite{res.Decls, res.Calls, res.Through, res.Stores, res.Pointers, res.Macros}
	for _, xs := range all {
		for _, x := range xs {
			locs = append(locs, Loc{File: x.File, Line: x.Line})
		}
	}
	conds := e.condNotes(ctx, locs)
	i := 0
	for _, xs := range all {
		for k := range xs {
			xs[k].Cond = conds[i]
			i++
		}
	}

	switch {
	case len(res.Defs) == 0:
		res.Hint = "no function definition found; the uses were looked up by name only. " + def.Hint
	case !sig.ok:
		res.Hint = "the signature could not be read, so function-pointer types were not matched"
	case res.Truncated:
		res.Hint = "the list of uses was capped; narrow with --dir"
	case len(res.Stores) > 0 || len(res.Pointers) > 0:
		res.Hint = "the pointer types are matched by text (return and parameter types, names dropped); a pointer declared through another typedef, or a cast, is not seen"
	}
	return res, nil
}

// sigThrough は F を入れた表のメンバーを通して呼ぶ所を Through に足す（表ごと、メンバーごとに
// 1 回）。呼び出しの引数の数も数える。
func (e *Engine) sigThrough(ctx context.Context, res *SigImpactResult) {
	done := map[string]bool{}
	seen := map[string]bool{}
	for _, st := range res.Stores {
		if st.How != "table" || st.Into == "" {
			continue
		}
		ow, mem, ok := strings.Cut(st.Into, ".")
		if !ok || done[st.Into+"@"+st.Func] {
			continue
		}
		done[st.Into+"@"+st.Func] = true
		sites, unsure := e.memberCallSites(ctx, Slot{Struct: ow, Member: mem}, st.Func)
		sites = e.dropCompiledOut(ctx, sites)
		res.ThroughUnsure += unsure
		for _, s := range sites {
			k := search.FileKey(s.File) + ":" + strconv.Itoa(s.CallLine)
			if seen[k] {
				continue
			}
			seen[k] = true
			x := SigSite{File: e.Rel(s.File), Line: s.CallLine, Func: s.Func, Text: strings.TrimSpace(s.Text), Into: st.Into, Args: -1}
			if args, ok := memberCallArgs(e.Abs(s.File), s.CallLine, mem); ok {
				x.Args = len(args)
			}
			res.Through = append(res.Through, x)
		}
	}
}

// sigMacroUses は F を呼ぶマクロごとに、その名前を使っている所の数を数える（索引の参照）。
// signature を変えるだけならマクロの定義を直せば済むが、F の意味を変えるならそれだけの
// 所に届く。
func (e *Engine) sigMacroUses(ctx context.Context, ms []SigSite) {
	n := 0
	for i := range ms {
		if ms[i].Name == "" || strings.HasPrefix(ms[i].How, "redefines") || n >= 30 {
			continue
		}
		n++
		if refs, ok := search.GtagsRawRefLines(ctx, ms[i].Name, e.Root); ok {
			ms[i].Uses = len(refs)
		}
	}
}

func sortSigSites(xs []SigSite) {
	sort.SliceStable(xs, func(i, j int) bool {
		if xs[i].File != xs[j].File {
			return xs[i].File < xs[j].File
		}
		return xs[i].Line < xs[j].Line
	})
}

// defineAround は line 行が #define（継続行の途中を含む）の中なら、そのマクロの名前を返す。
func defineAround(lines []string, line int) (string, bool) {
	start := line
	for start > 1 && strings.HasSuffix(strings.TrimRight(lines[start-2], " \t\r"), "\\") {
		start--
	}
	m := reDefineHead.FindStringSubmatch(lines[start-1])
	if m == nil {
		return "", false
	}
	return m[1], true
}

// reStoreInto は `x->m = F;`、`p = &F` の左辺の名前と右辺の名前。
var reStoreInto = regexp.MustCompile(`([A-Za-z_]\w*)\s*(?:\[[^\]]*\]\s*)?=\s*(?:\([^()]*\)\s*)?&?\s*([A-Za-z_]\w*)\s*[;,)]`)

// declNotBefore は、呼び出しの前に来ても宣言にはならない語。
var declNotBefore = map[string]bool{"return": true, "else": true, "do": true, "case": true, "goto": true, "sizeof": true}

// isDeclaration は name( の前の文字 before から、その行が宣言（プロトタイプ）かを見る。
// 前に型の名前（か *）があり、関数の外にあるもの。関数の中では extern で始まるものだけ。
func isDeclaration(before string, lines []string, line int, fileScope bool) bool {
	b := strings.TrimSpace(before)
	if strings.HasPrefix(b, "extern ") {
		return true
	}
	if !fileScope {
		return false
	}
	if b == "" {
		// GNU 流で戻り値の型が前の行にあるもの（`int\nfoo(void);`）
		if line < 2 {
			return false
		}
		p := strings.TrimSpace(stripCommentsKeepQuotes(lines[line-2]))
		return p != "" && (isIdentChar(p[len(p)-1]) || strings.HasSuffix(p, "*")) && !strings.HasPrefix(p, "#")
	}
	b = strings.TrimRight(b, "* \t")
	if b == "" || !isIdentChar(b[len(b)-1]) {
		return false
	}
	i := len(b)
	for i > 0 && isIdentChar(b[i-1]) {
		i--
	}
	return !declNotBefore[b[i:]]
}

// sigType は名前を落とした関数の型。
type sigType struct {
	ret      string
	params   []string
	variadic bool
	ok       bool
}

func (s sigType) String() string {
	ps := append([]string(nil), s.params...)
	if s.variadic {
		ps = append(ps, "...")
	}
	return s.ret + " (" + strings.Join(ps, ", ") + ")"
}

func (s sigType) equal(o sigType) bool {
	return s.ok && o.ok && s.ret == o.ret && s.variadic == o.variadic && strings.Join(s.params, ",") == strings.Join(o.params, ",")
}

// parseSignature は `int foo(SSL *s, int n)` を、名前を落とした型にする。
func parseSignature(sig, name string) (sigType, bool) {
	loc := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*\(`).FindStringIndex(sig)
	if loc == nil {
		return sigType{}, false
	}
	end := closingParen(sig, loc[1]-1)
	if end < 0 {
		return sigType{}, false
	}
	return makeSigType(sig[:loc[0]], sig[loc[1]:end])
}

func makeSigType(ret, params string) (sigType, bool) {
	t := sigType{ret: normType(ret), ok: true}
	if t.ret == "" {
		return sigType{}, false
	}
	for _, p := range splitTopCommas(params) {
		p = strings.TrimSpace(p)
		if p == "..." {
			t.variadic = true
			continue
		}
		if p == "" || p == "void" {
			continue
		}
		t.params = append(t.params, normParam(p))
	}
	return t, true
}

// closingParen は s[open] の ( に対応する ) の位置（無ければ -1）。
func closingParen(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func splitTopCommas(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// typeNoise は型を比べるときに落とす語（記憶域、inline、属性）。
var typeNoise = map[string]bool{"static": true, "extern": true, "inline": true, "register": true, "typedef": true}

var reTypeWord = regexp.MustCompile(`[A-Za-z_]\w*|\*|\S`)

// normType は型の書き方を揃える（落とす語を落とし、* の前後の空白を無くす）。
func normType(s string) string {
	var ws []string
	for _, w := range reTypeWord.FindAllString(s, -1) {
		// __owur、__must_check、__init のような属性のマクロも落とす
		if typeNoise[w] || strings.HasPrefix(w, "__") {
			continue
		}
		ws = append(ws, w)
	}
	return strings.ReplaceAll(strings.Join(ws, " "), " *", "*")
}

var builtinTypeWord = map[string]bool{"int": true, "char": true, "short": true, "long": true, "unsigned": true, "signed": true,
	"float": true, "double": true, "void": true, "_Bool": true, "bool": true, "const": true, "volatile": true}

// normParam は引数 1 つの名前を落とした型。
func normParam(p string) string {
	// 関数ポインタの引数 `int (*cb)(int)` は名前だけ落とす
	if m := regexp.MustCompile(`\(\s*\*\s*[A-Za-z_]\w*\s*\)`).FindStringIndex(p); m != nil {
		return normType(p[:m[0]] + "(*)" + p[m[1]:])
	}
	// 配列は指す型へのポインタ
	arr := false
	if i := strings.IndexByte(p, '['); i >= 0 {
		p, arr = p[:i], true
	}
	ws := reTypeWord.FindAllString(p, -1)
	if n := len(ws); n >= 2 {
		last, prev := ws[n-1], ws[n-2]
		if reIdentifier.MatchString(last) && !builtinTypeWord[last] && prev != "struct" && prev != "union" && prev != "enum" {
			ws = ws[:n-1]
		}
	}
	t := normType(strings.Join(ws, " "))
	if arr {
		t += "*"
	}
	return t
}

// reFuncPtrDecl は関数ポインタの宣言（`ret (*name)(params)`）。
var reFuncPtrDecl = regexp.MustCompile(`\(\s*\*\s*([A-Za-z_]\w*)\s*\)\s*\(`)

// matchingPointers は F と同じ型の関数ポインタ（typedef、メンバー、変数）を探す。
func (e *Engine) matchingPointers(ctx context.Context, scope string, sig sigType, seen map[string]bool, key func(string, int) string) []SigSite {
	ms, err := search.Search(ctx, search.Options{
		Pattern: `\(\s*\*\s*[A-Za-z_]\w*\s*\)\s*\(`, Dir: scope, Regex: true, CaseSensitive: true,
		FileGlob: search.SourceGlob, ContextLines: -1,
	})
	if err != nil {
		return nil
	}
	var out []SigSite
	for _, m := range ms {
		abs := e.Abs(m.File)
		lines, err := search.CachedLines(abs)
		if err != nil || m.Line < 1 || m.Line > len(lines) {
			continue
		}
		// 宣言が次の行へ続くことがある（引数の並びが長い）
		end := m.Line + 6
		if end > len(lines) {
			end = len(lines)
		}
		text := stripCommentsKeepQuotes(strings.Join(lines[m.Line-1:end], "\n"))
		loc := reFuncPtrDecl.FindStringSubmatchIndex(text)
		if loc == nil {
			continue
		}
		before := text[:loc[0]]
		// 戻り値の型は同じ行の、文の始まり（; { } , の後ろ）から
		if i := strings.LastIndexAny(before, ";{}\n"); i >= 0 {
			before = before[i+1:]
		}
		open := loc[1] - 1
		close := closingParen(text, open)
		if close < 0 {
			continue
		}
		t, ok := makeSigType(before, text[open+1:close])
		if !ok || !t.equal(sig) {
			continue
		}
		rel := e.Rel(abs)
		if seen[key(rel, m.Line)] {
			continue
		}
		seen[key(rel, m.Line)] = true
		kind := "member or variable"
		if regexp.MustCompile(`\btypedef\b`).MatchString(before) {
			kind = "typedef"
		}
		out = append(out, SigSite{File: rel, Line: m.Line, Name: text[loc[2]:loc[3]], Kind: kind, Text: strings.TrimSpace(lines[m.Line-1])})
	}
	// typedef の名前で宣言したメンバーと変数（`ambuild_function ambuild;`）も同じ型
	var typedefs []string
	for _, p := range out {
		if p.Kind == "typedef" && len(typedefs) < sigMaxTypedefs {
			typedefs = append(typedefs, p.Name)
		}
	}
	for _, td := range typedefs {
		ms, err := search.Search(ctx, search.Options{
			Pattern: `\b` + regexp.QuoteMeta(td) + `\s+[A-Za-z_]\w*\s*[;,=\[]`, Dir: scope, Regex: true, CaseSensitive: true,
			FileGlob: search.SourceGlob, ContextLines: -1,
		})
		if err != nil {
			continue
		}
		re := regexp.MustCompile(`\b` + regexp.QuoteMeta(td) + `\s+([A-Za-z_]\w*)\s*[;,=\[]`)
		for _, m := range ms {
			abs := e.Abs(m.File)
			lines, err := search.CachedLines(abs)
			if err != nil || m.Line < 1 || m.Line > len(lines) {
				continue
			}
			sm := re.FindStringSubmatch(stripCommentsKeepQuotes(lines[m.Line-1]))
			// 戻り値の型として使う行（`ambuild_function get(void);`）は ( が続くので当たらない
			if sm == nil || strings.HasPrefix(strings.TrimSpace(lines[m.Line-1]), "typedef") {
				continue
			}
			rel := e.Rel(abs)
			if seen[key(rel, m.Line)] {
				continue
			}
			seen[key(rel, m.Line)] = true
			out = append(out, SigSite{File: rel, Line: m.Line, Name: sm[1], Kind: "member or variable of type " + td, Text: strings.TrimSpace(lines[m.Line-1])})
		}
	}
	return out
}

// sigMaxTypedefs は、宣言を引き直す typedef の数の上限。
const sigMaxTypedefs = 10
