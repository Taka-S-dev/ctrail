package search

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// #if の条件を、ビルドの設定（Profile）で評価する。
//
// 値は 3 つ: 真・偽・分からない。設定に書かれていない名前は「分からない」のままにし、
// 偽とはみなさない（生成されるヘッダーやビルドのコマンドで渡されることがある）。
// 分からない名前があっても、&& の片方が偽なら偽、|| の片方が真なら真と決まる。
// 答えには、決め手になった名前（分からないときは分からなかった名前）を添える。

// Tri は 3 つの値の真偽。
type Tri int8

const (
	TriUnknown Tri = 0
	TriTrue    Tri = 1
	TriFalse   Tri = -1
)

func (t Tri) String() string {
	switch t {
	case TriTrue:
		return "true"
	case TriFalse:
		return "false"
	}
	return "unknown"
}

// LineEval は 1 行（または 1 つの条件）の評価。Names は、決まったときは決め手の名前、
// 分からないときは分からなかった名前。
type LineEval struct {
	State Tri
	Names []string
}

// closedProfile は defines に無い名前を「定義されていない」とみなす設定（2 値の評価）。
func closedProfile(defines map[string]int) *Profile {
	p := NewProfile()
	p.Closed = true
	for k, v := range defines {
		p.Define(k, strconv.Itoa(v))
	}
	return p
}

func computeInactiveSet(lines []string, defines map[string]int) map[int]bool {
	fe := evalFile(lines, closedProfile(defines))
	inactive := make(map[int]bool)
	for i := range lines {
		if fe.regions[fe.lineRegion[i]].state == TriFalse {
			inactive[i+1] = true
		}
	}
	return inactive
}

// evalIfExpr は defines に無い名前を定義されていないとみなして式を評価する。
func evalIfExpr(expr string, defines map[string]int) bool {
	return closedProfile(defines).EvalExpr(expr).State == TriTrue
}

// EvalExpr は #if の式を 1 つ評価する。
func (p *Profile) EvalExpr(expr string) LineEval {
	v := evalExpr(expr, p.lookup(nil))
	return v.result()
}

// ファイル全体の評価
type regionInfo struct {
	state Tri
	names []string
}

// fileEval は 1 つのファイルを 1 つの設定で評価したもの。行ごとに、その行が入る
// ブロック（region）の番号を持つ。0 はどの #if にも入らない所（いつも真）。
type fileEval struct {
	mtime      time.Time
	size       int64
	lineRegion []int32
	regions    []regionInfo
	// branch は #if / #elif / #else の行 → その分岐のブロック
	branch map[int]int32
}

type evalFrame struct {
	parent ev // 外側のブロックの値
	taken  ev // 前の分岐のどれかが真か
}

// evalFile は行の並びを上から読み、行ごとのブロックの値を決める。ファイルの中の
// #define / #undef は、確かに通る所（真のブロック）のものなら後ろの条件に効かせ、
// 通るか分からない所のものなら、その名前を分からないにする。
func evalFile(lines []string, p *Profile) *fileEval {
	fe := &fileEval{
		lineRegion: make([]int32, len(lines)),
		regions:    []regionInfo{{state: TriTrue}},
		branch:     map[int]int32{},
	}
	local := map[string]macroDef{}
	look := p.lookup(local)
	var stack []evalFrame
	cur := int32(0)
	curEv := func() ev {
		r := fe.regions[cur]
		return ev{k: r.state != TriUnknown, v: b2i(r.state == TriTrue), n: r.names}
	}
	open := func(line int, v ev) {
		fe.regions = append(fe.regions, regionInfo{state: v.result().State, names: sortedNames(v.n)})
		cur = int32(len(fe.regions) - 1)
		fe.branch[line] = cur
	}
	// outer は開いているブロックの外側の番号（#endif で戻る先）。分岐の行
	// （#if / #elif / #else / #endif）は外側のブロックに入れる
	var outer []int32

	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "#") {
			fe.lineRegion[i] = cur
			continue
		}
		// 行末の \ で続く指示は 1 つにつなぐ。つなぐ行の数と長さには上限を置き、
		// 越えた分は読み飛ばして、その条件は分からないにする（途中までの式で決めない）
		start := i
		text, cut := joinDirective(lines, &i)
		body := strings.TrimSpace(stripDirectiveComment(text[1:]))
		word, rest := directiveWord(body)
		if cut && word != "define" && word != "undef" {
			rest = "?"
		}
		mark := func(r int32) {
			for k := start; k <= i; k++ {
				fe.lineRegion[k] = r
			}
		}
		switch word {
		case "if", "ifdef", "ifndef":
			mark(cur)
			parent := curEv()
			var cond ev
			switch {
			case parent.k && parent.v == 0:
				// 外側が偽なら中は読まない
			case guardName(word, rest) != "" && nextDefines(lines, i+1, guardName(word, rest)):
				cond = known(1) // インクルードガードは真とみなす
			default:
				cond = condOf(word, rest, look)
			}
			stack = append(stack, evalFrame{parent: parent, taken: cond})
			outer = append(outer, cur)
			open(start+1, evAnd(parent, cond))
		case "elif", "elifdef", "elifndef":
			if len(stack) == 0 {
				mark(cur)
				continue
			}
			top := &stack[len(stack)-1]
			mark(outer[len(outer)-1])
			var v ev
			if top.parent.k && top.parent.v == 0 {
				v = top.parent
			} else {
				w := "if"
				switch word {
				case "elifdef":
					w = "ifdef"
				case "elifndef":
					w = "ifndef"
				}
				cond := condOf(w, rest, look)
				v = evAnd(top.parent, evAnd(evNot(top.taken), cond))
				top.taken = evOr(top.taken, cond)
			}
			open(start+1, v)
		case "else":
			if len(stack) == 0 {
				mark(cur)
				continue
			}
			top := &stack[len(stack)-1]
			mark(outer[len(outer)-1])
			v := top.parent
			if !(top.parent.k && top.parent.v == 0) {
				v = evAnd(top.parent, evNot(top.taken))
			}
			top.taken = known(1)
			open(start+1, v)
		case "endif":
			if len(stack) == 0 {
				mark(cur)
				continue
			}
			cur = outer[len(outer)-1]
			outer = outer[:len(outer)-1]
			stack = stack[:len(stack)-1]
			mark(cur)
		case "define", "undef":
			mark(cur)
			name, val := splitDefine(rest)
			if name == "" {
				continue
			}
			state := fe.regions[cur].state
			if cut && state == TriTrue {
				state = TriUnknown // 値を読み切れない定義は、その名前を分からないにする
			}
			switch state {
			case TriTrue:
				if word == "define" {
					local[name] = macroDef{state: 1, value: val}
				} else {
					local[name] = macroDef{state: -1}
				}
			case TriUnknown:
				local[name] = macroDef{state: 0}
			}
		default:
			mark(cur)
		}
	}
	return fe
}

const (
	directiveMaxLines = 64        // 1 つの指示につなぐ行の数の上限
	directiveMaxBytes = 16 * 1024 // つないだ指示の長さの上限
)

// joinDirective は lines[*i] から行末の \ で続く行をつなぐ。*i は最後に読んだ行に進める。
// 上限を越えたら、残りの続きの行は読み飛ばすだけにし、cut を返す。
func joinDirective(lines []string, i *int) (string, bool) {
	text := strings.TrimSpace(lines[*i])
	cut := false
	for n := 0; strings.HasSuffix(strings.TrimSpace(lines[*i]), "\\") && *i+1 < len(lines); n++ {
		*i++
		if cut || n >= directiveMaxLines || len(text) > directiveMaxBytes {
			cut = true
			continue
		}
		text = strings.TrimSuffix(text, "\\") + " " + strings.TrimSpace(lines[*i])
	}
	return text, cut
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// directiveWord は指示の本体を、指示の語と残りに分ける（`if(X)`、`if!X` も）。
func directiveWord(body string) (string, string) {
	j := 0
	for j < len(body) && isIdentChar(body[j]) {
		j++
	}
	return body[:j], strings.TrimSpace(body[j:])
}

// condOf は #if / #ifdef / #ifndef の条件を評価する。
func condOf(word, rest string, look lookupFunc) ev {
	switch word {
	case "ifdef", "ifndef":
		name, _ := directiveWord(rest)
		if name == "" {
			return unknownEv(nil)
		}
		v := definedEv(name, look)
		if word == "ifndef" {
			v = evNot(v)
		}
		return v
	}
	return evalExpr(rest, look)
}

// guardName はインクルードガードの形（`#ifndef X`、`#if !defined(X)`）なら X を返す。
func guardName(word, rest string) string {
	switch word {
	case "ifndef":
		n, _ := directiveWord(rest)
		return n
	case "if":
		s := strings.TrimSpace(rest)
		if !strings.HasPrefix(s, "!") {
			return ""
		}
		s = strings.TrimSpace(s[1:])
		if !strings.HasPrefix(s, "defined") {
			return ""
		}
		s = strings.TrimSpace(strings.TrimPrefix(s, "defined"))
		paren := strings.HasPrefix(s, "(")
		s = strings.TrimSpace(strings.TrimPrefix(s, "("))
		n, after := directiveWord(s)
		if paren {
			after = strings.TrimSpace(strings.TrimPrefix(after, ")"))
		}
		if after != "" {
			return ""
		}
		return n
	}
	return ""
}

// nextDefines は from 行（0 始まり）から先の最初の空でない行が `#define name` か。
func nextDefines(lines []string, from int, name string) bool {
	for k := from; k < len(lines) && k < from+3; k++ {
		t := strings.TrimSpace(lines[k])
		if t == "" {
			continue
		}
		if !strings.HasPrefix(t, "#") {
			return false
		}
		w, rest := directiveWord(strings.TrimSpace(t[1:]))
		if w != "define" {
			return false
		}
		n, _ := splitDefine(rest)
		return n == name
	}
	return false
}

// splitDefine は `NAME VALUE` を分ける。関数形のマクロ（NAME(x) ...）は値を空にする。
func splitDefine(rest string) (string, string) {
	name, after := directiveWord(rest)
	if name == "" || !isIdentStart(name[0]) {
		return "", ""
	}
	if strings.HasPrefix(rest[len(name):], "(") {
		return name, ""
	}
	return name, strings.TrimSpace(after)
}

// 設定ごと・ファイルごとの控え
var (
	evalCacheMu sync.Mutex
	evalCache   = map[string]*fileEval{}
)

const evalCacheMax = 4096

// fileEvalFor は path を p で評価したものを返す。ファイルの更新時刻と大きさが
// 変わらなければ、前に評価したものを使い回す。
func (p *Profile) fileEvalFor(path string) (*fileEval, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	key := path + "\x00" + p.Key()
	evalCacheMu.Lock()
	fe, ok := evalCache[key]
	evalCacheMu.Unlock()
	if ok && fe.mtime.Equal(info.ModTime()) && fe.size == info.Size() {
		return fe, nil
	}
	lines, err := cachedLines(path)
	if err != nil {
		return nil, err
	}
	fe = evalFile(lines, p)
	fe.mtime, fe.size = info.ModTime(), info.Size()
	evalCacheMu.Lock()
	if len(evalCache) >= evalCacheMax {
		evalCache = map[string]*fileEval{}
	}
	evalCache[key] = fe
	evalCacheMu.Unlock()
	return fe, nil
}

// EvalLine は path の line 行（1 始まり）がこの設定でコンパイルされるかを返す。
func (p *Profile) EvalLine(path string, line int) (LineEval, error) {
	fe, err := p.fileEvalFor(path)
	if err != nil {
		return LineEval{}, err
	}
	if line < 1 || line > len(fe.lineRegion) {
		return LineEval{State: TriTrue}, nil
	}
	r := fe.regions[fe.lineRegion[line-1]]
	return LineEval{State: r.state, Names: r.names}, nil
}

// EvalLines は path の lines の行（1 始まり）それぞれがこの設定でコンパイルされるかを返す。
// ファイルの評価は 1 回だけ引く（EvalLine を行ごとに呼ぶと、そのたびに更新時刻を見る）。
func (p *Profile) EvalLines(path string, lines []int) ([]LineEval, error) {
	fe, err := p.fileEvalFor(path)
	if err != nil {
		return nil, err
	}
	out := make([]LineEval, len(lines))
	for i, line := range lines {
		if line < 1 || line > len(fe.lineRegion) {
			out[i] = LineEval{State: TriTrue}
			continue
		}
		r := fe.regions[fe.lineRegion[line-1]]
		out[i] = LineEval{State: r.state, Names: r.names}
	}
	return out, nil
}

// EvalBranch は #if / #elif / #else の行（1 始まり）が開く分岐の値を返す。
func (p *Profile) EvalBranch(path string, line int) (LineEval, bool) {
	fe, err := p.fileEvalFor(path)
	if err != nil {
		return LineEval{}, false
	}
	idx, ok := fe.branch[line]
	if !ok {
		return LineEval{}, false
	}
	r := fe.regions[idx]
	return LineEval{State: r.state, Names: r.names}, true
}

// 式の評価
// ev は式の値。k が偽なら分からない。n は決め手の名前（分からないときは分からなかった名前）。
type ev struct {
	k bool
	v int64
	n []string
}

func known(v int64, names ...[]string) ev { return ev{k: true, v: v, n: joinNames(names...)} }
func unknownEv(names ...[]string) ev      { return ev{n: joinNames(names...)} }

func (x ev) result() LineEval {
	if !x.k {
		return LineEval{State: TriUnknown, Names: sortedNames(x.n)}
	}
	if x.v != 0 {
		return LineEval{State: TriTrue, Names: sortedNames(x.n)}
	}
	return LineEval{State: TriFalse, Names: sortedNames(x.n)}
}

// unknownNames は分からない値の名前だけを返す（決まった値の名前は、分からない理由ではない）。
func (x ev) unknownNames() []string {
	if x.k {
		return nil
	}
	return x.n
}

func joinNames(names ...[]string) []string {
	var out []string
	for _, ns := range names {
		out = append(out, ns...)
	}
	return out
}

func sortedNames(ns []string) []string {
	if len(ns) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func evNot(a ev) ev {
	if !a.k {
		return a
	}
	return known(b2i(a.v == 0), a.n)
}

// evAnd は 3 値の &&。片方が偽と決まれば、もう片方が分からなくても偽。
func evAnd(a, b ev) ev {
	switch {
	case a.k && a.v == 0:
		return known(0, a.n)
	case b.k && b.v == 0:
		return known(0, b.n)
	case a.k && b.k:
		return known(1, a.n, b.n)
	}
	return unknownEv(a.unknownNames(), b.unknownNames())
}

// evOr は 3 値の ||。片方が真と決まれば、もう片方が分からなくても真。
func evOr(a, b ev) ev {
	switch {
	case a.k && a.v != 0:
		return known(1, a.n)
	case b.k && b.v != 0:
		return known(1, b.n)
	case a.k && b.k:
		return known(0, a.n, b.n)
	}
	return unknownEv(a.unknownNames(), b.unknownNames())
}

func evArith(a, b ev, f func(x, y int64) (int64, bool)) ev {
	if a.k && b.k {
		if v, ok := f(a.v, b.v); ok {
			return known(v, a.n, b.n)
		}
		return unknownEv(a.n, b.n)
	}
	return unknownEv(a.unknownNames(), b.unknownNames())
}

// macroDef は 1 つの名前の状態。state は 1 = 定義あり、-1 = 定義なし、0 = 分からない。
type macroDef struct {
	state int8
	value string
}

type lookupFunc func(name string) macroDef

// lookup は名前を引く関数を返す。ファイルの中の定義（local）、設定、の順に見る。
func (p *Profile) lookup(local map[string]macroDef) lookupFunc {
	return func(name string) macroDef {
		if d, ok := local[name]; ok {
			return d
		}
		if d, ok := p.macros[name]; ok {
			return d
		}
		if p.Closed {
			return macroDef{state: -1}
		}
		return macroDef{state: 0}
	}
}

func definedEv(name string, look lookupFunc) ev {
	switch look(name).state {
	case 1:
		return known(1, []string{name})
	case -1:
		return known(0, []string{name})
	}
	return unknownEv([]string{name})
}

// ソースの #define は信用できない（細工したツリーもありうる）ので、評価の手間に上限を置く。
const (
	exprMaxDepth = 8     // マクロの値を展開する深さ
	exprMaxNest  = 256   // 括弧・前置の演算子・?: の入れ子
	exprMaxSteps = 20000 // 1 つの式の評価で読む項の数（展開した値の中も数える）
)

// exprShared は 1 つの式の評価の中で、展開した値の中まで共有するもの。
type exprShared struct {
	steps int
	// expanding は展開している途中の名前。値の中で自分を指す名前は（cpp と同じく）
	// 展開しない。ここでは分からないにする
	expanding map[string]bool
	// memo は名前の値を展開した結果。同じ名前を何度も使う値（A0 = A1+A1+A1 ...）が
	// 指数的に広がらないようにする
	memo map[string]ev
}

func evalExpr(expr string, look lookupFunc) ev {
	sh := &exprShared{expanding: map[string]bool{}, memo: map[string]ev{}}
	v := evalExprIn(expr, look, 0, sh)
	if sh.steps > exprMaxSteps {
		return unknownEv(nil)
	}
	return v
}

func evalExprIn(expr string, look lookupFunc, depth int, sh *exprShared) ev {
	e := &exprParser{s: strings.TrimSpace(expr), look: look, depth: depth, sh: sh}
	if e.s == "" {
		return unknownEv(nil)
	}
	v := e.ternary()
	e.skipWS()
	if e.bad || e.pos < len(e.s) {
		// 読めない式は分からない。読めた所までの名前は添える
		return unknownEv(v.n)
	}
	return v
}

type exprParser struct {
	s     string
	pos   int
	look  lookupFunc
	depth int
	nest  int
	sh    *exprShared
	bad   bool
}

// enter は入れ子を 1 つ深くする。上限を越えたら式を読めないものにする。
func (e *exprParser) enter() bool {
	e.nest++
	if e.nest > exprMaxNest {
		e.bad = true
		return false
	}
	return true
}

func (e *exprParser) leave() { e.nest-- }

// expand は name の値 value を評価する。深さの上限、展開の途中の名前（自分を指す値、
// A と B が互いを指す値）、手間の上限のどれかに当たれば分からない。
func (e *exprParser) expand(name, value string) ev {
	if v, ok := e.sh.memo[name]; ok {
		return v
	}
	if e.depth >= exprMaxDepth || e.sh.expanding[name] || e.sh.steps > exprMaxSteps {
		return unknownEv(nil)
	}
	e.sh.expanding[name] = true
	v := evalExprIn(value, e.look, e.depth+1, e.sh)
	delete(e.sh.expanding, name)
	e.sh.memo[name] = v
	return v
}

func (e *exprParser) skipWS() {
	for e.pos < len(e.s) && (e.s[e.pos] == ' ' || e.s[e.pos] == '\t') {
		e.pos++
	}
}

// peek は次が op か（op の後ろに続いて別の演算子になる字が来ないものだけ）。
func (e *exprParser) peek(op string, notFollowed string) bool {
	e.skipWS()
	if !strings.HasPrefix(e.s[e.pos:], op) {
		return false
	}
	if notFollowed != "" && e.pos+len(op) < len(e.s) && strings.IndexByte(notFollowed, e.s[e.pos+len(op)]) >= 0 {
		return false
	}
	return true
}

func (e *exprParser) ternary() ev {
	c := e.lor()
	if !e.peek("?", "") {
		return c
	}
	e.pos++
	if !e.enter() {
		return unknownEv(nil)
	}
	defer e.leave()
	a := e.ternary()
	if !e.peek(":", "") {
		e.bad = true
		return unknownEv(c.n, a.n)
	}
	e.pos++
	b := e.ternary()
	if c.k {
		pick := b
		if c.v != 0 {
			pick = a
		}
		if !pick.k {
			return pick
		}
		return known(pick.v, c.n, pick.n)
	}
	if a.k && b.k && a.v == b.v {
		return known(a.v, a.n, b.n)
	}
	return unknownEv(c.n, a.unknownNames(), b.unknownNames())
}

func (e *exprParser) lor() ev {
	l := e.land()
	for e.peek("||", "") {
		e.pos += 2
		l = evOr(l, e.land())
	}
	return l
}

func (e *exprParser) land() ev {
	l := e.bor()
	for e.peek("&&", "") {
		e.pos += 2
		l = evAnd(l, e.bor())
	}
	return l
}

func (e *exprParser) bor() ev {
	l := e.bxor()
	for e.peek("|", "|") {
		e.pos++
		l = evArith(l, e.bxor(), func(x, y int64) (int64, bool) { return x | y, true })
	}
	return l
}

func (e *exprParser) bxor() ev {
	l := e.band()
	for e.peek("^", "") {
		e.pos++
		l = evArith(l, e.band(), func(x, y int64) (int64, bool) { return x ^ y, true })
	}
	return l
}

func (e *exprParser) band() ev {
	l := e.equality()
	for e.peek("&", "&") {
		e.pos++
		l = evArith(l, e.equality(), func(x, y int64) (int64, bool) { return x & y, true })
	}
	return l
}

func (e *exprParser) equality() ev {
	l := e.relational()
	for {
		switch {
		case e.peek("==", ""):
			e.pos += 2
			l = evArith(l, e.relational(), func(x, y int64) (int64, bool) { return b2i(x == y), true })
		case e.peek("!=", ""):
			e.pos += 2
			l = evArith(l, e.relational(), func(x, y int64) (int64, bool) { return b2i(x != y), true })
		default:
			return l
		}
	}
}

func (e *exprParser) relational() ev {
	l := e.shift()
	for {
		switch {
		case e.peek("<=", ""):
			e.pos += 2
			l = evArith(l, e.shift(), func(x, y int64) (int64, bool) { return b2i(x <= y), true })
		case e.peek(">=", ""):
			e.pos += 2
			l = evArith(l, e.shift(), func(x, y int64) (int64, bool) { return b2i(x >= y), true })
		case e.peek("<", "<"):
			e.pos++
			l = evArith(l, e.shift(), func(x, y int64) (int64, bool) { return b2i(x < y), true })
		case e.peek(">", ">"):
			e.pos++
			l = evArith(l, e.shift(), func(x, y int64) (int64, bool) { return b2i(x > y), true })
		default:
			return l
		}
	}
}

func (e *exprParser) shift() ev {
	l := e.additive()
	for {
		switch {
		case e.peek("<<", ""):
			e.pos += 2
			l = evArith(l, e.additive(), func(x, y int64) (int64, bool) { return x << uint(y&63), y >= 0 })
		case e.peek(">>", ""):
			e.pos += 2
			l = evArith(l, e.additive(), func(x, y int64) (int64, bool) { return x >> uint(y&63), y >= 0 })
		default:
			return l
		}
	}
}

func (e *exprParser) additive() ev {
	l := e.multiplicative()
	for {
		switch {
		case e.peek("+", ""):
			e.pos++
			l = evArith(l, e.multiplicative(), func(x, y int64) (int64, bool) { return x + y, true })
		case e.peek("-", ""):
			e.pos++
			l = evArith(l, e.multiplicative(), func(x, y int64) (int64, bool) { return x - y, true })
		default:
			return l
		}
	}
}

func (e *exprParser) multiplicative() ev {
	l := e.unary()
	for {
		switch {
		case e.peek("*", ""):
			e.pos++
			l = evArith(l, e.unary(), func(x, y int64) (int64, bool) { return x * y, true })
		case e.peek("/", ""):
			e.pos++
			l = evArith(l, e.unary(), func(x, y int64) (int64, bool) {
				if y == 0 {
					return 0, false
				}
				return x / y, true
			})
		case e.peek("%", ""):
			e.pos++
			l = evArith(l, e.unary(), func(x, y int64) (int64, bool) {
				if y == 0 {
					return 0, false
				}
				return x % y, true
			})
		default:
			return l
		}
	}
}

func (e *exprParser) unary() ev {
	e.skipWS()
	if e.pos >= len(e.s) {
		e.bad = true
		return unknownEv(nil)
	}
	switch e.s[e.pos] {
	case '!', '~', '-', '+':
		if !e.enter() {
			return unknownEv(nil)
		}
		defer e.leave()
	}
	switch e.s[e.pos] {
	case '!':
		e.pos++
		return evNot(e.unary())
	case '~':
		e.pos++
		v := e.unary()
		if v.k {
			v.v = ^v.v
		}
		return v
	case '-':
		e.pos++
		v := e.unary()
		if v.k {
			v.v = -v.v
		}
		return v
	case '+':
		e.pos++
		return e.unary()
	}
	return e.primary()
}

func (e *exprParser) primary() ev {
	e.skipWS()
	if e.pos >= len(e.s) {
		e.bad = true
		return unknownEv(nil)
	}
	e.sh.steps++
	if e.sh.steps > exprMaxSteps {
		e.bad = true
		return unknownEv(nil)
	}
	c := e.s[e.pos]
	switch {
	case c == '(':
		e.pos++
		if !e.enter() {
			return unknownEv(nil)
		}
		defer e.leave()
		v := e.ternary()
		if !e.peek(")", "") {
			e.bad = true
			return v
		}
		e.pos++
		return v
	case c >= '0' && c <= '9':
		return e.number()
	case c == '\'':
		return e.char()
	case isIdentStart(c):
		start := e.pos
		for e.pos < len(e.s) && isIdentChar(e.s[e.pos]) {
			e.pos++
		}
		return e.ident(e.s[start:e.pos])
	}
	e.bad = true
	return unknownEv(nil)
}

func (e *exprParser) number() ev {
	start := e.pos
	for e.pos < len(e.s) && (isIdentChar(e.s[e.pos])) {
		e.pos++
	}
	lit := strings.TrimRight(e.s[start:e.pos], "uUlL")
	n, err := strconv.ParseInt(lit, 0, 64)
	if err != nil {
		u, uerr := strconv.ParseUint(lit, 0, 64)
		if uerr != nil {
			e.bad = true
			return unknownEv(nil)
		}
		n = int64(u)
	}
	return known(n)
}

func (e *exprParser) char() ev {
	end := strings.IndexByte(e.s[e.pos+1:], '\'')
	if end < 0 {
		e.bad = true
		return unknownEv(nil)
	}
	lit := e.s[e.pos : e.pos+end+2]
	e.pos += end + 2
	s, err := strconv.Unquote(lit)
	if err != nil || len(s) == 0 {
		return unknownEv(nil)
	}
	return known(int64(s[0]))
}

// args は `(...)` を読み飛ばし、中身を返す。
func (e *exprParser) args() (string, bool) {
	if !e.peek("(", "") {
		return "", false
	}
	depth := 0
	start := e.pos + 1
	for ; e.pos < len(e.s); e.pos++ {
		switch e.s[e.pos] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				in := e.s[start:e.pos]
				e.pos++
				return in, true
			}
		}
	}
	e.bad = true
	return "", false
}

// isOne は name が 1 と定義されているか（Linux の IS_BUILTIN と同じ見方）。
func (e *exprParser) isOne(name string) ev {
	d := e.look(name)
	switch d.state {
	case -1:
		return known(0, []string{name})
	case 1:
		v := e.expand(name, d.value)
		if !v.k {
			return unknownEv([]string{name})
		}
		return known(b2i(v.v == 1), []string{name})
	}
	return unknownEv([]string{name})
}

func (e *exprParser) ident(name string) ev {
	switch name {
	case "defined":
		e.skipWS()
		paren := e.pos < len(e.s) && e.s[e.pos] == '('
		if paren {
			e.pos++
			e.skipWS()
		}
		start := e.pos
		for e.pos < len(e.s) && isIdentChar(e.s[e.pos]) {
			e.pos++
		}
		n := e.s[start:e.pos]
		if n == "" {
			e.bad = true
			return unknownEv(nil)
		}
		if paren {
			if !e.peek(")", "") {
				e.bad = true
				return unknownEv([]string{n})
			}
			e.pos++
		}
		return definedEv(n, e.look)
	case "IS_ENABLED", "IS_BUILTIN", "IS_MODULE", "IS_REACHABLE":
		// Linux の Kconfig の書き方。y は CONFIG_X が 1、m は CONFIG_X_MODULE が 1
		if e.look(name).state == 1 {
			break // 設定が同じ名前を別に定義しているなら、そちらに任せる
		}
		in, ok := e.args()
		if !ok {
			return unknownEv([]string{name})
		}
		opt := strings.TrimSpace(in)
		if opt == "" || !isIdentStart(opt[0]) {
			return unknownEv([]string{name})
		}
		builtin := e.isOne(opt)
		module := e.isOne(opt + "_MODULE")
		switch name {
		case "IS_BUILTIN":
			return builtin
		case "IS_MODULE":
			return module
		case "IS_ENABLED":
			return evOr(builtin, module)
		default:
			return evOr(builtin, evAnd(module, definedEv("MODULE", e.look)))
		}
	}
	// 関数形のマクロの呼び出し（__has_include(x)、FOO(1)）は評価しない
	if e.peek("(", "") {
		if _, ok := e.args(); !ok {
			return unknownEv([]string{name})
		}
		return unknownEv([]string{name})
	}
	d := e.look(name)
	switch d.state {
	case -1:
		// 定義されていない名前は #if の中では 0
		return known(0, []string{name})
	case 1:
		v := e.expand(name, d.value)
		if !v.k {
			return unknownEv([]string{name})
		}
		return known(v.v, []string{name})
	}
	return unknownEv([]string{name})
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}
func isIdentChar(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
