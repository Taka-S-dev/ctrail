package search

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// 引数へ書き込む呼び出し（WRITE_ONCE、atomic_set、memcpy の宛先、木の中の #define）。
//
// `x = v` の形だけを書き込みと見ていると、並行に触るメンバー（カーネルの WRITE_ONCE や
// atomic_t）と、アドレスを渡して書かせるメンバー（ItemPointerSet(&tup->t_self, ...)）への
// 書き込みが、`refs --assign` から黙って消える。並行に触るメンバーでは、それがいちばん
// 大事な書き込みであることが多い。
//
// 判定は行の字面で、語が呼び出しの何番目の引数として、& 付きで渡されているかを見る。
//   - 書き込むと分かっている呼び出し（組み込みの表と、本体を読んで確かめた #define）は書き込み
//   - アドレスを本体の分からない関数に渡しているものは「書くかもしれない」。書き込みとは
//     言わないが、落とさずに別に出す
//   - それ以外の引数（値を渡している）は読み出し

// CallWrite は語の 1 つの出現が、呼び出しの引数として渡されているときの判定。
type CallWrite struct {
	Pos    int    // 語の先頭
	Callee string // 渡している先（関数ポインタの呼び出しなどで名前が無ければ空）
	Arg    int    // 何番目の引数か（0 起点）
	Addr   bool   // &x として渡している
	Sure   bool   // 書き込むと分かっている
	May    bool   // 書くかもしれない（アドレスを本体の分からない関数へ渡す、など）
	// ReadToo は今の値も読むこと（atomic_inc、set_bit、strcat）
	ReadToo bool
	// Value は書き込む値を渡している引数の位置（分からなければ -1）。WRITE_ONCE(x, v) の v
	Value int
	// Open は呼び出しの開き括弧の位置
	Open int
}

// writeRule は組み込みの書き込む呼び出し 1 つ。
type writeRule struct {
	target  int  // 書き込まれる引数の位置
	anyAddr bool // 呼び出し側では、& を付けて渡したどの引数でもよい（atomic_add(i, &v)）
	addr    bool // 宛先はアドレスで渡す（memset(&x, ...)）。false なら左辺値そのもの（WRITE_ONCE(x, v)）
	rmw     bool // 今の値も読む
	value   int  // 書く値の引数（-1 = 無い・分からない）
}

var exactWriteRules = map[string]writeRule{
	"WRITE_ONCE":         {target: 0, value: 1},
	"__WRITE_ONCE":       {target: 0, value: 1},
	"rcu_assign_pointer": {target: 0, value: 1},
	"RCU_INIT_POINTER":   {target: 0, value: 1},
	"smp_store_mb":       {target: 0, value: 1},
	"smp_store_release":  {target: 0, addr: true, value: 1},
	"memset":             {target: 0, addr: true, value: -1},
	"memcpy":             {target: 0, addr: true, value: -1},
	"memmove":            {target: 0, addr: true, value: -1},
	"bzero":              {target: 0, addr: true, value: -1},
	"explicit_bzero":     {target: 0, addr: true, value: -1},
	"strcpy":             {target: 0, addr: true, value: -1},
	"strncpy":            {target: 0, addr: true, value: -1},
	"strlcpy":            {target: 0, addr: true, value: -1},
	"strscpy":            {target: 0, addr: true, value: -1},
	"sprintf":            {target: 0, addr: true, value: -1},
	"snprintf":           {target: 0, addr: true, value: -1},
	"vsprintf":           {target: 0, addr: true, value: -1},
	"vsnprintf":          {target: 0, addr: true, value: -1},
	"scnprintf":          {target: 0, addr: true, value: -1},
	"vscnprintf":         {target: 0, addr: true, value: -1},
	"strcat":             {target: 0, addr: true, rmw: true, value: -1},
	"strncat":            {target: 0, addr: true, rmw: true, value: -1},
	"strlcat":            {target: 0, addr: true, rmw: true, value: -1},
	"INIT_LIST_HEAD":     {target: 0, addr: true, value: -1},
	"kref_init":          {target: 0, addr: true, value: -1},
}

var (
	// atomic_set / atomic64_inc / atomic_long_add_return / atomic_fetch_or_relaxed / local_dec ...
	// （C11 の atomic_store / atomic_exchange も同じ形）
	reAtomicWrite = regexp.MustCompile(`^(?:arch_|raw_)?(?:atomic|atomic64|atomic_long|local|local64|refcount)_(fetch_)?(set|inc|dec|add|sub|xchg|cmpxchg|try_cmpxchg|and|or|xor|andnot|store|exchange|compare_exchange)(?:_\w+)?$`)
	reXchg        = regexp.MustCompile(`^(?:arch_)?(?:try_)?(xchg|cmpxchg)(?:64|128|_local|_double)?(?:_relaxed|_acquire|_release)?$`)
	reBitWrite    = regexp.MustCompile(`^(?:__)?(?:test_and_)?(?:set|clear|change|assign)_bit(?:_lock|_unlock|_le)?$`)
	reGccAtomic   = regexp.MustCompile(`^__(?:atomic_(store|exchange|compare_exchange|fetch_\w+|\w+_fetch|test_and_set|clear)\w*|sync_\w+)$`)
	rePgAtomic    = regexp.MustCompile(`^pg_atomic_(write|unlocked_write|init|fetch_\w+|add_fetch|sub_fetch|exchange|compare_exchange|test_set_flag|clear_flag|unlocked_test_flag)(?:_\w+)?$`)
	reInterlocked = regexp.MustCompile(`^_?Interlocked(\w+)$`)
)

// builtinWriteRule は組み込みの表から name の規則を返す。
func builtinWriteRule(name string) (writeRule, bool) {
	if r, ok := exactWriteRules[name]; ok {
		return r, true
	}
	if m := reAtomicWrite.FindStringSubmatch(name); m != nil {
		r := writeRule{anyAddr: true, addr: true, rmw: true, value: -1}
		switch op := m[2]; {
		case m[1] == "" && (op == "set" || op == "store"):
			r.rmw, r.value = false, 1
		case op == "xchg" || op == "exchange":
			r.value = 1
		case op == "add" || op == "sub" || op == "and" || op == "or" || op == "xor" || op == "andnot" || m[1] != "":
			// カーネルの atomic_add(i, v) は宛先が 2 番目（C11 の atomic_fetch_add(obj, v) は 1 番目。
			// 呼び出し側では & の付いた方を見るので、どちらでも当たる）
			r.target = 1
		}
		return r, true
	}
	if m := reXchg.FindStringSubmatch(name); m != nil {
		r := writeRule{addr: true, rmw: true, value: -1}
		if m[1] == "xchg" {
			r.value = 1
		}
		return r, true
	}
	if reBitWrite.MatchString(name) {
		return writeRule{target: 1, addr: true, rmw: true, value: -1}, true
	}
	if m := reGccAtomic.FindStringSubmatch(name); m != nil {
		if name == "__sync_synchronize" {
			return writeRule{}, false
		}
		r := writeRule{addr: true, rmw: true, value: -1}
		if strings.HasPrefix(m[1], "store") {
			r.rmw, r.value = false, 1
		}
		return r, true
	}
	if m := rePgAtomic.FindStringSubmatch(name); m != nil {
		r := writeRule{addr: true, rmw: true, value: -1}
		switch m[1] {
		case "write", "unlocked_write", "init":
			r.rmw, r.value = false, 1
		case "exchange":
			r.value = 1
		}
		return r, true
	}
	if m := reInterlocked.FindStringSubmatch(name); m != nil {
		r := writeRule{addr: true, rmw: true, value: -1}
		if m[1] == "Exchange" || m[1] == "ExchangePointer" || m[1] == "Exchange64" {
			r.value = 1
		}
		return r, true
	}
	return writeRule{}, false
}

var exactReaders = map[string]bool{
	"memcmp": true, "bcmp": true, "strcmp": true, "strncmp": true, "strcasecmp": true, "strncasecmp": true,
	"strlen": true, "strnlen": true, "strchr": true, "strrchr": true, "strstr": true,
	"READ_ONCE": true, "smp_load_acquire": true, "test_bit": true,
	"sizeof": true, "typeof": true, "__typeof__": true, "_Alignof": true, "alignof": true, "__alignof__": true,
	"likely": true, "unlikely": true, "assert": true,
}

var reReader = regexp.MustCompile(`^(?:(?:arch_|raw_)?(?:atomic|atomic64|atomic_long|local|local64|refcount)_read\w*|atomic_load\w*|__atomic_load\w*|pg_atomic_read_\w+|rcu_dereference\w*|rcu_access_pointer)$`)

// isReaderCall は、アドレスを渡しても読むだけと分かっている呼び出しか。
func isReaderCall(name string) bool {
	return exactReaders[name] || reReader.MatchString(name)
}

// notCallee は、直後の ( が呼び出しではない語。
var notCallee = map[string]bool{"if": true, "while": true, "for": true, "switch": true, "return": true, "case": true, "do": true, "else": true}

// argCtx は語の出現が呼び出しの引数になっているときの、その呼び出しの形。
type argCtx struct {
	callee string
	arg    int
	addr   bool
	open   int
	bare   bool // 語だけ（受け手も & も括弧も無い）
	// member は呼んでいる名前の前に -> か . があること（関数ポインタのメンバーを呼ぶ）。
	// 同じ名前の関数やマクロの定義とは関係が無い
	member bool
}

// reArgRecvTail は語の直前の受け手の式（`s->`、`a.b[i].`、`(*p)->`、`(x)->`）。
var reArgRecvTail = regexp.MustCompile(`(?:(?:[A-Za-z_]\w*|\(\s*\*?\s*[A-Za-z_]\w*\s*\))(?:\s*\[[^\]]*\])*\s*(?:->|\.)\s*)+$`)

// argContext は text の pos から n 文字の語が、呼び出しの引数の式そのもの（`x`、`s->x`、
// `&s->x`、`&(s->x)`、`(char *)&x`）として渡されているかを返す。呼び出しが前の行から
// 続いているもの（引数の途中で改行）は、ここでは読めない。
func argContext(text string, pos, n int) (argCtx, bool) {
	var c argCtx
	c.bare = true
	i := pos
	before := strings.TrimRight(text[:i], " \t")
	if strings.HasSuffix(before, "->") || strings.HasSuffix(before, ".") {
		loc := reArgRecvTail.FindStringIndex(before)
		if loc == nil {
			return c, false
		}
		i = loc[0]
		c.bare = false
	}
	wrap := 0
	for {
		j := i
		for j > 0 && (text[j-1] == ' ' || text[j-1] == '\t') {
			j--
		}
		if j == 0 {
			return c, false
		}
		switch ch := text[j-1]; ch {
		case '&':
			if c.addr || (j >= 2 && text[j-2] == '&') {
				return c, false
			}
			prev := strings.TrimRight(text[:j-1], " \t")
			if loc := reCastTail.FindStringIndex(prev); loc != nil {
				// `(char *) &x`: キャストの前を見る
				c.addr, c.bare, i = true, false, loc[0]
				continue
			}
			if prev != "" {
				if p := prev[len(prev)-1]; isIdentChar(p) || p == ')' || p == ']' {
					return c, false // 2 項の &
				}
			}
			c.addr, c.bare, i = true, false, j-1
			continue
		case '(':
			if name, ok := calleeBefore(text, j-1); ok {
				if notCallee[name] {
					return c, false
				}
				c.callee, c.open, c.arg = name, j-1, 0
				c.member = memberCall(text, j-1, name)
				return c.finish(text, pos+n, wrap)
			}
			// 包む括弧
			wrap++
			c.bare = false
			i = j - 1
			continue
		case ',':
			open, idx := -1, 1
			depth := 0
		scan:
			for k := j - 2; k >= 0; k-- {
				switch text[k] {
				case ')', ']', '}':
					depth++
				case '[', '{':
					if depth == 0 {
						return c, false
					}
					depth--
				case '(':
					if depth == 0 {
						open = k
						break scan
					}
					depth--
				case ',':
					if depth == 0 {
						idx++
					}
				case ';':
					return c, false
				}
			}
			if open < 0 {
				return c, false
			}
			name, ok := calleeBefore(text, open)
			if !ok || notCallee[name] {
				return c, false
			}
			c.callee, c.open, c.arg = name, open, idx
			c.member = memberCall(text, open, name)
			return c.finish(text, pos+n, wrap)
		default:
			return c, false
		}
	}
}

// calleeBefore は open の位置の ( が呼び出しの括弧なら、呼んでいる名前を返す。
// `(*fn)(x)` や `tbl[i](x)` のように名前が無い呼び出しは空の名前で ok。
func calleeBefore(text string, open int) (string, bool) {
	m := open
	for m > 0 && (text[m-1] == ' ' || text[m-1] == '\t') {
		m--
	}
	if m == 0 {
		return "", false
	}
	if c := text[m-1]; c == ')' || c == ']' {
		return "", true
	}
	if !isIdentChar(text[m-1]) {
		return "", false
	}
	s := m
	for s > 0 && isIdentChar(text[s-1]) {
		s--
	}
	if s < m && text[s] >= '0' && text[s] <= '9' {
		return "", false
	}
	return text[s:m], true
}

// memberCall は open の位置の ( の前の name が、`->name` / `.name` の形か。
func memberCall(text string, open int, name string) bool {
	before := strings.TrimRight(text[:open], " \t")
	before = strings.TrimRight(strings.TrimSuffix(before, name), " \t")
	return name != "" && (strings.HasSuffix(before, "->") || strings.HasSuffix(before, "."))
}

// finish は語のあとが、包む括弧を閉じて引数の終わり（, か )）になっているかを見る。
func (c argCtx) finish(text string, k, wrap int) (argCtx, bool) {
	skip := func() {
		for k < len(text) && (text[k] == ' ' || text[k] == '\t') {
			k++
		}
	}
	for ; wrap > 0; wrap-- {
		skip()
		if k >= len(text) || text[k] != ')' {
			return c, false
		}
		k++
	}
	skip()
	if k >= len(text) || (text[k] != ',' && text[k] != ')') {
		return c, false
	}
	return c, true
}

// Writers は、引数へ書き込む呼び出しを木の中の #define まで含めて判定する。木ごとに 1 つ
// （WritersFor）で、マクロの本体を読んだ結果を名前ごとに控える。nil でも使え、そのときは
// 組み込みの表だけで判定する。
type Writers struct {
	root    string
	gen     uint64
	ctags   bool
	mu      sync.Mutex
	callees map[string]*calleeWrites
	members map[string]bool
	// macroNames は木の #define（と enum の値）の名前の並び（ソート済み）。値で渡している
	// 引数は #define でなければ書き込まれないので、関数の定義を引きに行く前にこれで落とす
	namesOnce  sync.Once
	macroNames []string
	namesKnown bool
}

// macroNameWait は名前の表を読むのに待つ上限（索引の横の控えから読むので普段はサブ秒）。
const macroNameWait = 3 * time.Second

// isMacroName は name が木の中で #define されている名前か。表が読めなければ known が false。
func (w *Writers) isMacroName(name string) (isMacro, known bool) {
	if w == nil || !w.ctags {
		return false, false
	}
	w.namesOnce.Do(func() {
		st := CtagsMacroWait(w.root, macroNameWait)
		if !st.Ready || st.Symbols.Macros == nil {
			return
		}
		names := st.Symbols.Macros
		if !sort.StringsAreSorted(names) {
			names = append([]string(nil), names...)
			sort.Strings(names)
		}
		w.macroNames, w.namesKnown = names, true
	})
	if !w.namesKnown {
		return false, false
	}
	i := sort.SearchStrings(w.macroNames, name)
	return i < len(w.macroNames) && w.macroNames[i] == name, true
}

var (
	writersMu     sync.Mutex
	writersByRoot = map[string]*Writers{}
)

// WritersFor は root の木の Writers を返す。索引が作り直されたら控えを捨てる。
func WritersFor(root string) *Writers {
	if root == "" {
		return nil
	}
	gen := IndexGen(root)
	writersMu.Lock()
	defer writersMu.Unlock()
	w := writersByRoot[root]
	if w == nil || w.gen != gen {
		w = &Writers{root: root, gen: gen, ctags: CtagsIndexed(root), callees: map[string]*calleeWrites{}, members: map[string]bool{}}
		writersByRoot[root] = w
	}
	return w
}

// paramWrite はマクロの引数 1 つへの書き込み方。
type paramWrite struct {
	lvalue  bool // 引数の式そのものへ書く（(x) = v、WRITE_ONCE(x, v)）
	lvMay   bool // 引数の式へ書くかもしれない（定義によって違う、&(x) を関数へ渡す）
	pointee bool // 引数の指す先へ書く（*(p) = v、(p)->m = v、memset(p, ...)）
	passed  bool // 引数（ポインタ）を本体の分からない関数へ渡す: 指す先へ書くかもしれない
	rmw     bool // 今の値も読む
	value   int  // 書く値を受け取る引数の位置（-1 = 無い・分からない）
}

// calleeWrites は呼び出し先 1 つ（関数形式のマクロか関数）の、引数ごとの書き込み方。
type calleeWrites struct {
	params   []paramWrite
	variadic bool
	// isFunc は関数であること。関数は値で受け取るので、引数の式そのものへは書かない
	// （& を付けて渡したものの指す先へ書くだけ）
	isFunc bool
}

func (m *calleeWrites) param(i int) paramWrite {
	if i < len(m.params) {
		return m.params[i]
	}
	if m.variadic {
		// ... に入った引数は、どこへ行くか分からない
		return paramWrite{passed: true, lvMay: !m.isFunc, value: -1}
	}
	return paramWrite{value: -1}
}

const (
	calleeWriteDepth = 3  // 呼び出し先から呼び出し先へ辿る段の上限
	funcBodyMaxLines = 60 // 本体を読む関数の長さの上限（これより長ければ本体は読まない）
)

// callee は name が関数形式のマクロか、定義の分かる関数なら、引数ごとの書き込み方を返す
// （分からなければ nil）。
func (w *Writers) callee(name string) *calleeWrites {
	return w.calleeAt(name, 0)
}

func (w *Writers) calleeAt(name string, depth int) *calleeWrites {
	if w == nil || name == "" || !w.ctags || depth > calleeWriteDepth {
		return nil
	}
	w.mu.Lock()
	m, ok := w.callees[name]
	if !ok {
		// 読んでいる間の自分への再帰（本体で自分を呼ぶ）を止める
		w.callees[name] = nil
	}
	w.mu.Unlock()
	if ok {
		return m
	}
	m = w.loadCallee(name, depth)
	w.mu.Lock()
	w.callees[name] = m
	w.mu.Unlock()
	return m
}

// loadCallee は name の #define（関数形式）をすべて読み、引数ごとの書き込み方をまとめる。
// #define が無く関数の定義があれば、その引数の宣言（const T * なら読むだけ）と、短い本体を読む。
// 定義が複数あって答えが違う引数は「書くかもしれない」にする。
func (w *Writers) loadCallee(name string, depth int) *calleeWrites {
	hits, _ := CtagsFindDefinitions(name, w.root)
	var defs []*calleeWrites
	abs := func(f string) string {
		if !filepath.IsAbs(f) {
			return filepath.Join(w.root, f)
		}
		return f
	}
	for _, h := range hits {
		if h.Kind != "define" {
			continue
		}
		params, variadic, body, ok := defineBody(abs(h.File), h.Line, name)
		if !ok {
			continue
		}
		cw := &calleeWrites{variadic: variadic}
		for _, p := range params {
			cw.params = append(cw.params, w.analyzeParam(name, body, p, params, depth))
		}
		defs = append(defs, cw)
	}
	if len(defs) == 0 {
		for _, h := range hits {
			if h.Kind != "func" {
				continue
			}
			if cw, ok := w.funcWrites(abs(h.File), h.Line, name, depth); ok {
				defs = append(defs, cw)
			}
		}
	}
	if len(defs) == 0 {
		return nil
	}
	out := defs[0]
	for _, d := range defs[1:] {
		n := max(len(out.params), len(d.params))
		merged := make([]paramWrite, n)
		for i := range merged {
			a, b := out.param(i), d.param(i)
			pw := paramWrite{value: -1}
			pw.lvalue = a.lvalue && b.lvalue
			pw.pointee = a.pointee && b.pointee
			pw.lvMay = !pw.lvalue && (a.lvalue || b.lvalue || a.lvMay || b.lvMay)
			pw.passed = !pw.pointee && (a.pointee || b.pointee || a.passed || b.passed)
			pw.rmw = a.rmw || b.rmw
			if a.value == b.value {
				pw.value = a.value
			}
			merged[i] = pw
		}
		out = &calleeWrites{params: merged, variadic: out.variadic || d.variadic, isFunc: out.isFunc && d.isFunc}
	}
	return out
}

// memberOnly は word が struct のメンバーとしてだけ定義されている（変数・関数・マクロとしては
// 無い）か。メンバーの名前をそのままマクロに渡す（offsetof で位置を取る）書き方の判定に使う。
func (w *Writers) memberOnly(word string) bool {
	if w == nil || !w.ctags {
		return false
	}
	w.mu.Lock()
	v, ok := w.members[word]
	w.mu.Unlock()
	if ok {
		return v
	}
	hits, _ := CtagsFindDefinitions(word, w.root)
	v = len(hits) > 0
	for _, h := range hits {
		if h.Kind != "member" {
			v = false
			break
		}
	}
	w.mu.Lock()
	w.members[word] = v
	w.mu.Unlock()
	return v
}

var reDefineFunc = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_]\w*)\(([^)]*)\)(.*)$`)

// funcWrites は file の line 行から始まる関数 name の定義を読み、引数ごとの書き込み方を返す。
// `const T *p` の引数は読むだけ。本体が短ければ、本体で指す先へ書くかを読む。長ければ
// const でない引数は「書くかもしれない」。
func (w *Writers) funcWrites(file string, line int, name string, depth int) (*calleeWrites, bool) {
	lines, err := CachedLines(file)
	if err != nil || line < 1 || line > len(lines) {
		return nil, false
	}
	// 引数の並び（`name(` から対応する `)` まで。数行にまたがってよい）
	var sig strings.Builder
	last := line
	for i := line; i <= len(lines) && i < line+12; i++ {
		sig.WriteString(lines[i-1])
		sig.WriteByte('\n')
		last = i
		if s := sig.String(); strings.Contains(s, "{") || strings.Contains(s, ";") {
			break
		}
	}
	code := CodeLines(lines[line-1 : last])
	text := strings.Join(code, "\n")
	at := -1
	for _, p := range wordPositions(text, name) {
		rest := strings.TrimLeft(text[p+len(name):], " \t\n")
		if strings.HasPrefix(rest, "(") {
			at = len(text) - len(rest)
			break
		}
	}
	if at < 0 {
		return nil, false
	}
	args := callArgs(text, at)
	closeAt := matchParen(text, at)
	if closeAt < 0 {
		return nil, false
	}
	cw := &calleeWrites{isFunc: true}
	var names []string
	var consts []bool
	for _, a := range args {
		a = strings.TrimSpace(a)
		switch a {
		case "", "void":
			continue
		case "...":
			cw.variadic = true
			continue
		}
		names = append(names, paramName(a))
		consts = append(consts, constPointee(a))
	}
	// 本体（{ から対応する } まで）。短いときだけ読む
	body, ok := funcBody(lines, line, text[closeAt+1:])
	for i, n := range names {
		pw := paramWrite{value: -1}
		switch {
		case consts[i]:
			// 読むだけ
		case ok && n != "":
			pw = w.analyzeParam(name, body, n, names, depth)
			// 値で受け取った引数への代入は、呼び出し側の式を変えない
			pw.lvalue, pw.lvMay, pw.value = false, false, -1
		default:
			pw.passed = true
		}
		cw.params = append(cw.params, pw)
	}
	return cw, true
}

// funcBody は定義の行 line から、引数の並びのあと（after）に続く本体を、コメント・文字列を
// 落として返す。本体が funcBodyMaxLines 行より長い、または読めなければ ok が false。
func funcBody(lines []string, line int, after string) (string, bool) {
	if t := strings.TrimSpace(after); t != "" && !strings.HasPrefix(t, "{") {
		// 古い形の引数の宣言や属性。読まない
		if !strings.Contains(t, "{") {
			return "", false
		}
	}
	end := min(len(lines), line+funcBodyMaxLines)
	code := CodeLines(lines[line-1 : end])
	text := strings.Join(code, "\n")
	open := strings.IndexByte(text, '{')
	if open < 0 {
		return "", false
	}
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[open : i+1], true
			}
		}
	}
	return "", false
}

var reParamName = regexp.MustCompile(`([A-Za-z_]\w*)\s*(?:\[[^\]]*\]\s*)*$`)

// paramName は引数の宣言（`const struct x *p`、`int a[4]`）の名前（読めなければ ""）。
func paramName(decl string) string {
	if strings.Contains(decl, "(") {
		return "" // 関数ポインタの引数
	}
	m := reParamName.FindStringSubmatch(decl)
	if m == nil || !strings.ContainsAny(decl, " \t*") {
		return ""
	}
	return m[1]
}

// constPointee は引数の宣言が、指す先を書き換えないポインタ（`const T *p`）か。
// `T *const p` や `const T **pp` は書き換えうるので false。
func constPointee(decl string) bool {
	if strings.Count(decl, "*") != 1 {
		return false
	}
	head := decl[:strings.IndexByte(decl, '*')]
	for _, t := range strings.Fields(strings.NewReplacer("(", " ", ")", " ").Replace(head)) {
		if t == "const" {
			return true
		}
	}
	return false
}

var (
	reDefBlockComment = regexp.MustCompile(`/\*.*?\*/`)
	reDefLineComment  = regexp.MustCompile(`//.*$`)
)

// defineBody は file の line 行の `#define name(params) body` を継続行までつないで読む。
func defineBody(file string, line int, name string) (params []string, variadic bool, body string, ok bool) {
	lines, err := CachedLines(file)
	if err != nil || line < 1 || line > len(lines) {
		return nil, false, "", false
	}
	var b strings.Builder
	for i := line; i <= len(lines) && i < line+200; i++ {
		l := strings.TrimRight(lines[i-1], " \t\r")
		cont := strings.HasSuffix(l, "\\")
		b.WriteString(strings.TrimSuffix(l, "\\"))
		b.WriteByte(' ')
		if !cont {
			break
		}
	}
	text := reDefLineComment.ReplaceAllString(reDefBlockComment.ReplaceAllString(b.String(), " "), "")
	m := reDefineFunc.FindStringSubmatch(text)
	if m == nil || m[1] != name {
		return nil, false, "", false
	}
	for _, p := range strings.Split(m[2], ",") {
		p = strings.TrimSpace(p)
		switch {
		case p == "":
			continue
		case p == "...":
			variadic = true
			continue
		case strings.HasSuffix(p, "..."):
			variadic = true
			p = strings.TrimSpace(strings.TrimSuffix(p, "..."))
		}
		params = append(params, p)
	}
	return params, variadic, m[3], true
}

var reCompoundAssign = regexp.MustCompile(`^((?:\+|-|\*|/|%|&|\||\^|<<|>>)?=)(?:[^=]|$)`)

// reMemberChainAssign は引数のあとの `->m.n[i] = v`（指す先への書き込み）。
var reMemberChainAssign = regexp.MustCompile(`^(?:->\s*[A-Za-z_]\w*|\[[^\]]*\])(?:\s*(?:->|\.)\s*[A-Za-z_]\w*|\s*\[[^\]]*\])*\s*(?:((?:\+|-|\*|/|%|&|\||\^|<<|>>)?=)(?:[^=]|$)|\+\+|--)`)

// reArrowTailArg は引数のあとの `->m.n,`（指す先のメンバーを呼び出しの引数に渡す）。
// 1 つ目の組は最後のメンバーの名前。
var reArrowTailArg = regexp.MustCompile(`^->(?:\s*[A-Za-z_]\w*\s*(?:->|\.))*\s*([A-Za-z_]\w*)\s*[,)]`)

// analyzeParam はマクロの本体 body で、引数 param がどう書き込まれるかを読む。
func (w *Writers) analyzeParam(self, body, param string, params []string, depth int) paramWrite {
	pw := paramWrite{value: -1}
	paramIdx := func(expr string) int {
		e := strings.TrimSpace(expr)
		for strings.HasPrefix(e, "(") && strings.HasSuffix(e, ")") {
			e = strings.TrimSpace(e[1 : len(e)-1])
		}
		for i, p := range params {
			if p == e {
				return i
			}
		}
		return -1
	}
	for _, p := range wordPositions(body, param) {
		// 包む括弧を外した範囲 [l, r)
		l, r := p, p+len(param)
		for {
			a := l
			for a > 0 && (body[a-1] == ' ' || body[a-1] == '\t') {
				a--
			}
			b := r
			for b < len(body) && (body[b] == ' ' || body[b] == '\t') {
				b++
			}
			if a == 0 || b >= len(body) || body[a-1] != '(' || body[b] != ')' {
				break
			}
			if _, call := calleeBefore(body, a-1); call {
				break
			}
			l, r = a-1, b+1
		}
		before := strings.TrimRight(body[:l], " \t")
		after := strings.TrimLeft(body[r:], " \t")
		if strings.HasSuffix(before, "->") || strings.HasSuffix(before, ".") || strings.HasSuffix(before, "##") || strings.HasPrefix(after, "##") || strings.HasSuffix(before, "#") {
			continue // メンバーの名前・貼り合わせ・文字列化に使っている
		}
		deref := false
		if strings.HasSuffix(before, "*") {
			pre := strings.TrimRight(strings.TrimSuffix(before, "*"), " \t")
			if pre == "" || strings.ContainsRune("(=,;{}!&|?:", rune(pre[len(pre)-1])) || strings.HasSuffix(pre, "return") {
				deref = true
			}
		}
		if m := reCompoundAssign.FindStringSubmatch(after); m != nil {
			if deref {
				pw.pointee = true
			} else if !strings.HasSuffix(before, "&") {
				pw.lvalue = true
			}
			if m[1] != "=" {
				pw.rmw = true
			} else if v := paramIdx(rhsExpr(after[len(m[1]):])); v >= 0 {
				pw.value = v
			}
			continue
		}
		if strings.HasPrefix(after, "++") || strings.HasPrefix(after, "--") || strings.HasSuffix(before, "++") || strings.HasSuffix(before, "--") {
			if deref {
				pw.pointee = true
			} else {
				pw.lvalue = true
			}
			pw.rmw = true
			continue
		}
		if m := reMemberChainAssign.FindStringSubmatch(after); m != nil {
			pw.pointee = true
			if m[1] != "=" {
				pw.rmw = true
			}
			continue
		}
		// `&p->m` / `&(p)->m.n` を呼び出しに渡す: 指す先の一部のアドレス
		if mm := reArrowTailArg.FindStringSubmatchIndex(after); mm != nil {
			at := len(body) - len(after) + mm[2]
			last := after[mm[2]:mm[3]]
			if ac, ok := argContext(body, at, len(last)); ok && ac.addr && ac.callee != self && !isReaderCall(ac.callee) && !ac.member {
				if r, ok := builtinWriteRule(ac.callee); ok {
					if (ac.arg == r.target || r.anyAddr) && r.addr {
						pw.pointee, pw.rmw = true, pw.rmw || r.rmw
					}
				} else if inner := w.calleeAt(ac.callee, depth+1); inner != nil {
					ip := inner.param(ac.arg)
					pw.pointee = pw.pointee || ip.pointee
					pw.passed = pw.passed || (!ip.pointee && (ip.passed || ip.lvMay))
				} else {
					pw.passed = true
				}
			} else if ok && ac.addr && ac.member {
				pw.passed = true
			}
			continue
		}
		// ポインタを別の所へ置く（`x = p;`、`return p;`）: その先で書かれるかもしれない
		if t := before; (strings.HasSuffix(t, "=") && !strings.HasSuffix(t, "==") && !strings.HasSuffix(t, "!=") &&
			!strings.HasSuffix(t, "<=") && !strings.HasSuffix(t, ">=")) || strings.HasSuffix(t, "return") {
			if after == "" || strings.ContainsRune(";,)}", rune(after[0])) {
				pw.passed = true
				continue
			}
		}
		ac, ok := argContext(body, p, len(param))
		if !ok || ac.callee == self || isReaderCall(ac.callee) {
			continue
		}
		if r, ok := builtinWriteRule(ac.callee); ok {
			if ac.arg != r.target && !(r.anyAddr && ac.addr) {
				continue
			}
			switch {
			case r.addr == ac.addr:
				pw.lvalue = true // &(p) を宛先に渡す、WRITE_ONCE(p, v)
			case r.addr && !ac.addr:
				pw.pointee = true // memset(p, ...)、atomic_set(p, v)
			default:
				continue
			}
			pw.rmw = pw.rmw || r.rmw
			if r.value >= 0 && ac.open >= 0 {
				if args := callArgs(body, ac.open); r.value < len(args) {
					if v := paramIdx(args[r.value]); v >= 0 {
						pw.value = v
					}
				}
			}
			continue
		}
		if inner := w.calleeAt(ac.callee, depth+1); inner != nil && !ac.member {
			ip := inner.param(ac.arg)
			if ac.addr {
				pw.lvalue = pw.lvalue || ip.pointee
				pw.lvMay = pw.lvMay || ip.passed
				continue
			}
			pw.lvalue = pw.lvalue || ip.lvalue
			pw.lvMay = pw.lvMay || ip.lvMay
			pw.pointee = pw.pointee || ip.pointee
			pw.passed = pw.passed || ip.passed
			pw.rmw = pw.rmw || ip.rmw
			if ip.value >= 0 {
				if args := callArgs(body, ac.open); ip.value < len(args) {
					if v := paramIdx(args[ip.value]); v >= 0 {
						pw.value = v
					}
				}
			}
			continue
		}
		// 本体の分からない関数へ渡す
		if ac.addr {
			pw.lvMay = true
		} else {
			pw.passed = true
		}
	}
	return pw
}

// rhsExpr は代入の右辺（; か、深さ 0 の , か、閉じていない ) まで）。
func rhsExpr(s string) string {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				return s[:i]
			}
			depth--
		case ',', ';':
			if depth == 0 {
				return s[:i]
			}
		}
	}
	return s
}

// callArgs は open の位置の ( から始まる引数を、深さ 0 の , で分けて返す（閉じていなければ
// 読めたところまで）。
func callArgs(text string, open int) []string {
	if open < 0 || open >= len(text) || text[open] != '(' {
		return nil
	}
	var out []string
	depth, start := 0, open+1
	for i := open + 1; i < len(text); i++ {
		switch text[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				return append(out, strings.TrimSpace(text[start:i]))
			}
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(text[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(text[start:]))
}

// wordPositions は text の中の word（識別子の切れ目で区切られたもの）の先頭の位置。
func wordPositions(text, word string) []int {
	var out []int
	if word == "" {
		return nil
	}
	for i := 0; ; {
		j := strings.Index(text[i:], word)
		if j < 0 {
			return out
		}
		p := i + j
		end := p + len(word)
		if (p == 0 || !isIdentChar(text[p-1])) && (end == len(text) || !isIdentChar(text[end])) {
			out = append(out, p)
		}
		i = end
	}
}

// CallWriteAt は text の pos にある word の出現が、呼び出しの引数として書き込まれるかを返す。
// 呼び出しの引数でなければ ok が false。w は nil でもよい（組み込みの表だけで判定する）。
func (w *Writers) CallWriteAt(text string, pos int, word string) (CallWrite, bool) {
	ac, ok := argContext(text, pos, len(word))
	if !ok {
		return CallWrite{}, false
	}
	cw := CallWrite{Pos: pos, Callee: ac.callee, Arg: ac.arg, Addr: ac.addr, Open: ac.open, Value: -1}
	switch {
	case ac.callee == "offsetof" || ac.callee == "__builtin_offsetof" || ac.callee == "offsetofend":
		// メンバーの位置を取っている。その位置から書き込む（sysfs の store）ことがある
		cw.May = ac.bare && ac.arg >= 1
		return cw, true
	case isReaderCall(ac.callee):
		return cw, true
	}
	if r, ok := builtinWriteRule(ac.callee); ok && !ac.member {
		switch {
		case (ac.arg == r.target || (r.anyAddr && ac.addr)) && r.addr == ac.addr:
			cw.Sure, cw.ReadToo, cw.Value = true, r.rmw, r.value
		case ac.arg == r.target && r.addr && !ac.addr && !ac.bare:
			// memcpy(s->buf, ...): buf が配列なら buf への書き込み、ポインタなら指す先への書き込み。
			// 型を見ないので言い切らない
			cw.May = true
		}
		return cw, true
	}
	var m *calleeWrites
	if !ac.member {
		if isMacro, known := w.isMacroName(ac.callee); ac.addr || isMacro || !known {
			m = w.callee(ac.callee)
		} else {
			// 値で渡している引数を、#define でない呼び出し（関数）は書き換えない
			return cw, true
		}
	}
	if m != nil {
		pw := m.param(ac.arg)
		switch {
		case ac.addr:
			cw.Sure = pw.pointee
			cw.May = !pw.pointee && (pw.passed || pw.lvMay)
		case m.isFunc:
			// 値で渡している。指す先は呼び出し側の式そのものではない
		case pw.lvalue:
			cw.Sure, cw.Value = true, pw.value
		case pw.lvMay:
			cw.May = true
		case ac.bare && w.memberOnly(word):
			// メンバーの名前をそのままマクロに渡している（offsetof に使う、など）
			cw.May = true
		}
		cw.ReadToo = cw.Sure && pw.rmw
		return cw, true
	}
	// 定義の分からない呼び出し（関数ポインタ、木の外の関数）: アドレスを渡していれば書くかもしれない
	cw.May = ac.addr
	return cw, true
}

// CallWritesIn は text の中の word の出現のうち、呼び出しの引数になっているものの判定を返す。
func (w *Writers) CallWritesIn(text, word string) []CallWrite {
	var out []CallWrite
	for _, p := range wordPositions(text, word) {
		if cw, ok := w.CallWriteAt(text, p, word); ok {
			out = append(out, cw)
		}
	}
	return out
}

// lineWrites は 1 行（コメント・文字列を落としたもの）が word へ書き込む（sure）か、
// 書くかもしれない（may）か。sure なら may は false。
func (w *Writers) lineWrites(text, word string, assign *regexp.Regexp) (sure, may bool) {
	if assign.MatchString(text) {
		return true, false
	}
	if !strings.Contains(text, "(") {
		return false, false
	}
	for _, cw := range w.CallWritesIn(text, word) {
		if cw.Sure {
			return true, false
		}
		may = may || cw.May
	}
	return false, may
}

var reOffsetofTail = regexp.MustCompile(`\b(?:offsetof|__builtin_offsetof|offsetofend)\s*\(\s*(?:(?:struct|union)\s+)?([A-Za-z_]\w*)\s*,\s*$`)

// MemberNameArg は text の pos にある word が、メンバーの名前をそのまま渡している出現かを返す。
// `offsetof(struct T, word)` なら typ は T（struct / union は付けない）。メンバーとしてだけ
// 定義されている名前をマクロの引数に渡している（`ATTR(name, word)` が中で offsetof を取る、
// など）なら typ は空で ok。どちらでもなければ ok が false。
func (w *Writers) MemberNameArg(text string, pos int, word string) (typ string, ok bool) {
	if m := reOffsetofTail.FindStringSubmatch(text[:pos]); m != nil {
		return m[1], true
	}
	ac, found := argContext(text, pos, len(word))
	if !found || !ac.bare {
		return "", false
	}
	return "", w.memberOnly(word)
}
