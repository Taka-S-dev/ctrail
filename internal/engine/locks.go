package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- locks: 関数の中で、どのロックをどこで持っているか ----

// LockOp はロックを取る・放す呼び出し1つ。
type LockOp struct {
	Line int    `json:"line"`
	Op   string `json:"op"` // acquire / release / try / release-all
	Func string `json:"func"`
	Lock string `json:"lock"`
	// Guessed は、表に無く、名前の形（*_lock / *_unlock など）から取る・放すと推したこと
	Guessed bool `json:"guessed,omitempty"`
	// Returned は、呼び出し先がロックを持ったまま返す（その関数を読んで分かった）ので、
	// 戻り値を受けた変数のロックを取ったとみなしたこと
	Returned bool   `json:"returned_locked,omitempty"`
	Text     string `json:"text,omitempty"`
}

// LockedCall はロックを持って呼んでいる呼び出し1つ。
type LockedCall struct {
	Line int    `json:"line"`
	Func string `json:"func"`
	// Held はその行で持っているロック。末尾の ? は、一部の道でだけ持っていること
	Held []string `json:"held"`
}

// LockExit はロックを持ったまま抜ける所（return か、関数の終わり）。
type LockExit struct {
	Line int      `json:"line"`
	Kind string   `json:"kind"` // return / end
	Held []string `json:"held"` // 末尾の ? は、一部の道でだけ持っていること
	Text string   `json:"text,omitempty"`
}

// LockUnheld は、その道では取っていないロックを放している所。
type LockUnheld struct {
	Line int    `json:"line"`
	Lock string `json:"lock"`
	// Maybe は、一部の道でだけ取っていないこと（ほかの道では取っている）
	Maybe bool   `json:"maybe,omitempty"`
	Text  string `json:"text,omitempty"`
}

type LocksResult struct {
	Func string `json:"func"`
	File string `json:"file"`
	Line int    `json:"line"`
	End  int    `json:"end"`
	// Locked は、名前が _locked で終わること（呼ぶ側がロックを持っている決まり）
	Locked bool         `json:"locked,omitempty"`
	Ops    []LockOp     `json:"ops"`
	Calls  []LockedCall `json:"calls"`
	// Exits はロックを持ったまま抜ける所。Returns は見た抜け道の数
	Exits   []LockExit   `json:"exits"`
	Returns int          `json:"returns"`
	Unheld  []LockUnheld `json:"unheld,omitempty"`
	// BackGoto は、後ろへの goto（retry:）を辿らなかったこと
	BackGoto bool `json:"back_goto,omitempty"`
	// Capped は、1 点の持ち方の数が上限を超えて、一部の道を捨てたこと
	Capped bool `json:"capped,omitempty"`
	// CallsLeftOut は、ロックを持って呼んでいる呼び出しのうち、マクロ（Assert など）の
	// 呼び出しとして一覧から外した数（--all で残す）
	CallsLeftOut int `json:"calls_left_out,omitempty"`
	// ReturnsLocked は、ロックを持ったまま返すと分かった呼び出し先（このロックを追うのに使った）
	ReturnsLocked []string `json:"returns_locked,omitempty"`
	Note          string   `json:"note"`
	Hint          string   `json:"hint,omitempty"`
}

// LocksOptions は locks の問い合わせ。
type LocksOptions struct {
	Word string
	File string
	Line int
	// All は、ロックを持って呼んでいる呼び出しに、マクロの呼び出しも残すこと
	All bool
}

const locksNote = "heuristic: locks are matched by the text of their argument (no aliasing), " +
	"locks taken inside callees are seen only when the callee name looks like a lock (*_lock, *_unlock, lock_*, *_trylock) " +
	"or when `x = F(...)` calls a function that returns with a lock held (one level), " +
	"loop bodies are walked once, only the first branch of #if is read"

// lkScan はロックを追った結果（1 つの関数）。
type lkScan struct {
	w *lkWalker
}

// lockScan は code の start〜end 行の関数の本体を読み、道ごとにロックを追う。
func lockScan(code []string, start, end int, t *lockTable) *lkScan {
	return lockScanNames(code, start, end, t.withNames(codeIdents(code)))
}

// codeIdents はコードの中の識別子の集合。
func codeIdents(code []string) map[string]bool {
	names := map[string]bool{}
	for _, l := range code {
		for i := 0; i < len(l); i++ {
			if !isIdentByte(l[i]) || (i > 0 && isIdentByte(l[i-1])) {
				continue
			}
			j := i
			for j < len(l) && isIdentByte(l[j]) {
				j++
			}
			names[l[i:j]] = true
			i = j - 1
		}
	}
	return names
}

func lockScanNames(code []string, start, end int, t *lockTable) *lkScan {
	src := lockSource(code, start, end)
	p := &lkParser{s: src.s}
	open := strings.IndexByte(src.s, '{')
	w := &lkWalker{src: src, t: t, gotos: map[string]lkSet{}, seen: map[string]bool{},
		opSeen: map[[2]int]bool{}, calls: map[[2]int]*lkCallAcc{}, unheld: map[string]*lkUnheldAcc{},
		atLine: map[int]lkSet{}, stmtAt: map[int]lkSet{}}
	if open < 0 {
		return &lkScan{w: w}
	}
	body, n := p.parseBlock(open + 1)
	w.scopes = append(w.scopes, nil)
	out := lkSet{nil} // 入口では何も持っていない
	// 宣言に書いた決まり（`__must_hold(&l)`、`__releases(&l)`）のロックは、入口で持っている
	var entry lkHeld
	for _, m := range reLkMustHold.FindAllStringSubmatchIndex(src.s[:open], -1) {
		k := lkKey(lkAssertMark, lockExpr(src.s[m[4]:m[5]]))
		w.addOp(m[0], src.s[m[2]:m[3]], lockAssert, k, false, src.s[m[0]:m[1]])
		entry = entry.add(k)
	}
	if entry != nil {
		out = lkSet{entry}
	}
	for _, s := range body {
		out = w.exec(s, out)
	}
	w.scopes = w.scopes[:len(w.scopes)-1]
	w.exit(src.line(max(n-1, 0)), "end", out, "}")
	return &lkScan{w: w}
}

// reLkMustHold は宣言に書く、入口でロックを持っている決まり（sparse の注釈）。
var reLkMustHold = regexp.MustCompile(`\b(__must_hold|__releases)\s*\(\s*([^()]*(?:\([^()]*\))?[^()]*?)\s*\)`)

// heldNames は持ち方の集合を、ロックの名前の一覧にする（一部の道でだけなら末尾に ?）。
// scoped は guard() のロックも入れるか。scoped でなければ（持ったまま抜けるかを見るとき）、
// 持っていると言い切った（呼ぶ側が持っている）ロックも数えない。
func heldNames(states lkSet, scoped bool) []string {
	count := map[string]int{}
	for _, h := range states {
		seen := map[string]bool{}
		for _, k := range h {
			if seen[k] || !scoped && (strings.HasPrefix(k, "~") || strings.HasPrefix(k, lkAssertMark)) || strings.HasPrefix(k, lkFactMark) {
				continue
			}
			seen[k] = true
			count[k]++
		}
	}
	keys := make([]string, 0, len(count))
	for k := range count {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		n := lkKeyName(k)
		if count[k] < len(states) {
			n += "?"
		}
		out = append(out, n)
	}
	return out
}

// heldAt は line 行で持っているロック（呼び出しの行ならその呼び出しの時点）。
func (s *lkScan) heldAt(line int) []string {
	if st, ok := s.w.atLine[line]; ok {
		return heldNames(st, true)
	}
	return heldNames(s.w.stmtAt[line], true)
}

func (s *lkScan) result() LocksResult {
	w := s.w
	r := LocksResult{Ops: w.ops, Calls: []LockedCall{}, Exits: []LockExit{}, BackGoto: w.backGoto, Capped: w.capped, Note: locksNote}
	if r.Ops == nil {
		r.Ops = []LockOp{}
	}
	sort.SliceStable(r.Ops, func(a, b int) bool { return r.Ops[a].Line < r.Ops[b].Line })
	var cs []*lkCallAcc
	for _, c := range w.calls {
		cs = append(cs, c)
	}
	sort.Slice(cs, func(a, b int) bool {
		if cs[a].line != cs[b].line {
			return cs[a].line < cs[b].line
		}
		return cs[a].name < cs[b].name
	})
	for _, c := range cs {
		if h := heldNames(c.states, true); len(h) > 0 || strings.HasSuffix(c.name, "_locked") {
			if h == nil {
				h = []string{}
			}
			r.Calls = append(r.Calls, LockedCall{Line: c.line, Func: c.name, Held: h})
		}
	}
	for _, x := range w.exits {
		r.Returns++
		if h := heldNames(x.states, false); len(h) > 0 {
			r.Exits = append(r.Exits, LockExit{Line: x.line, Kind: x.kind, Held: h, Text: x.text})
		}
	}
	sort.SliceStable(r.Exits, func(a, b int) bool { return r.Exits[a].Line < r.Exits[b].Line })
	for _, u := range w.unheld {
		r.Unheld = append(r.Unheld, LockUnheld{Line: u.line, Lock: lkKeyName(u.key), Maybe: u.lacking < u.states, Text: u.text})
	}
	sort.Slice(r.Unheld, func(a, b int) bool { return r.Unheld[a].Line < r.Unheld[b].Line })
	return r
}

// Locks は関数 word（または file の line 行を含む関数）の本体を読み、ロックを取る・放す所、
// ロックを持って呼んでいる所、ロックを持ったまま抜ける道を返す。
func (e *Engine) Locks(ctx context.Context, word, file string, line int) (LocksResult, error) {
	return e.LocksWith(ctx, LocksOptions{Word: word, File: file, Line: line})
}

// LocksWith は Locks に --all を足したもの。
func (e *Engine) LocksWith(ctx context.Context, o LocksOptions) (LocksResult, error) {
	word, file, line := o.Word, o.File, o.Line
	if file == "" || line < 1 {
		if word == "" {
			return LocksResult{}, errors.New("pass a function name, or file and line")
		}
		loc, err := e.ResolveFunc(ctx, word)
		if err != nil {
			return LocksResult{}, err
		}
		file, line = loc.File, loc.Line
	}
	abs := e.Abs(file)
	lines, err := search.CachedLines(abs)
	if err != nil {
		return LocksResult{}, err
	}
	var fr search.FuncRange
	for _, x := range search.CachedFunctionRanges(abs) {
		if !x.Table && x.Start <= line && line <= x.End {
			fr = x
		}
	}
	if fr.Start == 0 {
		return LocksResult{}, fmt.Errorf("%s:%d is not inside a function body", e.Rel(abs), line)
	}
	code := search.CodeLines(lines)
	t := lockTableFor(e.Root)
	s := lockScan(code, fr.Start, fr.End, t)
	// 取っていないロックを放していれば、その変数に `x = F(...)` で入れた F がロックを
	// 持ったまま返すかを読み、そうなら読み直す（放していなければ読まない: 速さのため）
	rets := e.returnsLocked(ctx, code, fr.Start, fr.End, t, s)
	if len(rets) > 0 {
		s = lockScan(code, fr.Start, fr.End, t.withReturns(rets))
	}
	r := s.result()
	r.Func, r.File, r.Line, r.End = fr.Name, e.Rel(abs), fr.Start, fr.End
	if r.Func == "" {
		r.Func = word
	}
	for n := range rets {
		r.ReturnsLocked = append(r.ReturnsLocked, n)
	}
	sort.Strings(r.ReturnsLocked)
	if !o.All {
		r.Calls, r.CallsLeftOut = e.dropMacroCalls(r.Calls)
	}
	r.Locked = strings.HasSuffix(r.Func, "_locked")
	var hints []string
	switch {
	case r.Locked && len(r.Unheld) > 0:
		hints = append(hints, "the name ends in _locked: the caller holds the lock, so releasing one not taken here can be by design; `callers "+r.Func+" --held` shows what each caller holds")
	case r.Locked:
		hints = append(hints, "the name ends in _locked: the caller is expected to hold the lock; `callers "+r.Func+" --held` shows what each caller holds")
	case len(r.Unheld) > 0:
		hints = append(hints, "a lock released here but not taken on the path is taken by a caller (`callers "+r.Func+" --held`) or by a callee that returns it locked and was not recognized (only `x = F(...)` one level down is read)")
	case len(r.Ops) == 0:
		hints = append(hints, "no lock calls seen; locks taken by the callers are not visible here (`callers "+r.Func+" --held`), and lock functions with other names can be added under \"locks\" in .ctrail/config.json")
	}
	if r.CallsLeftOut > 0 {
		hints = append(hints, strconv.Itoa(r.CallsLeftOut)+" calls to macros, getters (BufferGetPage, PageIsAllVisible) and common primitives made with a lock held were left out of the list; --all keeps them")
	}
	r.Hint = strings.Join(hints, "; ")
	return r, nil
}

// assertedLocks は関数 name が持っていると言い切るロック（「名前 at 行」）。読めなければ空。
func (e *Engine) assertedLocks(ctx context.Context, name string) []string {
	r, err := e.LocksWith(ctx, LocksOptions{Word: name})
	if err != nil {
		return nil
	}
	var out []string
	for _, op := range r.Ops {
		if op.Op == "assert" {
			out = append(out, op.Lock+" at "+strconv.Itoa(op.Line))
		}
	}
	return out
}

// reLockGetter は値を読むだけの名前の形（BufferGetPage、PageIsAllVisible、ItemPointerEquals）。
var reLockGetter = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*?(Get|Is|Equals)[A-Z0-9]\w*$|^[A-Z][A-Za-z0-9]*Equals$`)

// dropMacroCalls は、ロックを持って呼んでいる呼び出しから、マクロの呼び出しと、値を読む
// だけの名前（BufferGetPage などの形、memcpy などのよくある関数）を外す。_locked で終わる
// 名前は残す。マクロの名前の表が読めなければ何も外さない。
func (e *Engine) dropMacroCalls(cs []LockedCall) ([]LockedCall, int) {
	macros := search.CtagsMacroWait(e.Root, macroWaitBudget)
	if !macros.Ready {
		return cs, 0
	}
	names := macros.Symbols.Macros
	isMacro := func(n string) bool {
		i := sort.SearchStrings(names, n)
		return i < len(names) && names[i] == n
	}
	out := cs[:0:0]
	dropped := 0
	for _, c := range cs {
		if !strings.HasSuffix(c.Func, "_locked") && (isMacro(c.Func) || cKeyword[c.Func] || likelyTrivial(c.Func, "") || reLockGetter.MatchString(c.Func)) {
			dropped++
			continue
		}
		out = append(out, c)
	}
	if out == nil {
		out = []LockedCall{}
	}
	return out, dropped
}

// returnsLockedMax は、ロックを持ったまま返すかを読む呼び出し先の数の上限（1 つの関数あたり）。
const returnsLockedMax = 24

// returnsLocked は、関数の本体で `x = F(...)` と呼んでいる F のうち、ロックを持ったまま
// x になる値を返すもの（`return buffer;` の時に buffer のロックを持っている）を、そのロックの
// 種類と一緒に返す。呼び出し先は 1 段だけ読む（その中の呼び出し先のことは見ない）。
// 読むのは、first（呼び出し先を見ずに追った結果）で、取っていないのに放しているロックの
// 変数 x に入れている F だけ。
func (e *Engine) returnsLocked(ctx context.Context, code []string, start, end int, t *lockTable, first *lkScan) map[string]string {
	wanted := map[string]bool{}
	for _, u := range first.w.unheld {
		if _, expr, _ := strings.Cut(u.key, "\x00"); expr != "" {
			wanted[expr] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	cands := map[string]bool{}
	for i := start; i <= end && i <= len(code); i++ {
		for _, m := range reAssignCall.FindAllStringSubmatch(code[i-1], -1) {
			n := m[2]
			if !wanted[m[1]] || cKeyword[n] || cands[n] {
				continue
			}
			if _, ok := t.lookup(n); ok {
				continue
			}
			cands[n] = true
		}
	}
	if len(cands) == 0 {
		return nil
	}
	names := make([]string, 0, len(cands))
	for n := range cands {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) > returnsLockedMax {
		names = names[:returnsLockedMax]
	}
	out := map[string]string{}
	for _, n := range names {
		if ctx.Err() != nil {
			break
		}
		if class := e.calleeReturnsLocked(ctx, n, t); class != "" {
			out[n] = class
		}
	}
	return out
}

// reAssignCall は `x = F(`、`x = (T) F(` の x と F。
var reAssignCall = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*=\s*(?:\([^()]*\)\s*)?([A-Za-z_]\w*)\s*\(`)

// calleeReturnsLocked は関数 name がロックを持ったまま戻り値を返すなら、そのロックの種類を
// 返す（返さない・読めないなら空）。結果は Engine に覚えておく。
func (e *Engine) calleeReturnsLocked(ctx context.Context, name string, t *lockTable) string {
	if v, ok := e.retLocked.Load(name); ok {
		return v.(string)
	}
	class := ""
	if loc, err := e.ResolveFunc(ctx, name); err == nil && loc.File != "" {
		abs := e.Abs(loc.File)
		if lines, err := search.CachedLines(abs); err == nil {
			for _, fr := range search.CachedFunctionRanges(abs) {
				if fr.Table || fr.Start > loc.Line || loc.Line > fr.End {
					continue
				}
				s := lockScan(search.CodeLines(lines), fr.Start, fr.End, t)
				class = returnedLockClass(s)
				break
			}
		}
	}
	if ctx.Err() == nil {
		e.retLocked.Store(name, class)
	}
	return class
}

// returnedLockClass は、`return X;` の所で X のロックを持っている道があれば、その種類を返す。
func returnedLockClass(s *lkScan) string {
	for _, x := range s.w.exits {
		if x.kind != "return" {
			continue
		}
		ret := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(x.text, "return")), ";"))
		if ret == "" || !reLkIdent.MatchString(ret) {
			continue
		}
		for _, h := range x.states {
			for _, k := range h {
				class, expr, _ := strings.Cut(k, "\x00")
				if expr == ret && !strings.HasPrefix(class, "~") {
					return class
				}
			}
		}
	}
	return ""
}

var reLkIdent = regexp.MustCompile(`^[A-Za-z_]\w*$`)

// lockScanCache は（ファイル, 関数の始まり）→ ロックを追った結果。callers --held で、
// 同じ関数の中の呼び出しを何度も引くので使い回す。
type lockScanCache struct {
	mu    sync.Mutex
	t     *lockTable
	files map[string]*guardFile
	names map[string]map[string]bool
	scans map[string]*lkScan
}

func (c *lockScanCache) heldAt(ctx context.Context, e *Engine, absFile string, line int) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files == nil {
		c.files, c.scans, c.names = map[string]*guardFile{}, map[string]*lkScan{}, map[string]map[string]bool{}
	}
	f, ok := c.files[absFile]
	if !ok {
		f = &guardFile{}
		if lines, err := search.CachedLines(absFile); err == nil {
			f.code = search.CodeLines(lines)
			f.frs = search.CachedFunctionRanges(absFile)
		}
		c.files[absFile] = f
		c.names[absFile] = codeIdents(f.code)
	}
	var fr search.FuncRange
	for _, x := range f.frs {
		if !x.Table && x.Start <= line && line <= x.End {
			fr = x
		}
	}
	if fr.Start == 0 {
		return nil
	}
	key := fmt.Sprintf("%s:%d", absFile, fr.Start)
	s, ok := c.scans[key]
	if !ok {
		t := c.t.withNames(c.names[absFile])
		s = lockScanNames(f.code, fr.Start, fr.End, t)
		if e != nil {
			if rets := e.returnsLocked(ctx, f.code, fr.Start, fr.End, c.t, s); len(rets) > 0 {
				s = lockScanNames(f.code, fr.Start, fr.End, t.withReturns(rets))
			}
		}
		c.scans[key] = s
	}
	return s.heldAt(line)
}

// noteHeld は呼び出し元の木の各行（呼び出しの行）に、その行で持っているロックを付ける。
// 上の段（呼び出し元の呼び出し元）が呼び出しの時に持っているロックは、その関数の中でも
// 持っているので、HeldOuter として下の段へ運ぶ（全部の呼び出し元が持っていれば確か、
// 一部だけなら末尾に ?）。
func (e *Engine) noteHeld(ctx context.Context, ns []CallerNode) {
	c := &lockScanCache{t: lockTableFor(e.Root)}
	var walk func([]CallerNode)
	walk = func(xs []CallerNode) {
		for i := range xs {
			n := &xs[i]
			if n.Func != "" && !n.Table {
				abs := e.Abs(n.File)
				n.Held = c.heldAt(ctx, e, abs, n.CallLine)
				for k := range n.MoreCalls {
					n.MoreCalls[k].Held = c.heldAt(ctx, e, abs, n.MoreCalls[k].CallLine)
				}
			}
			walk(n.Callers)
			if n.Func != "" && !n.Table {
				n.HeldOuter = outerHeld(n.Callers)
			}
		}
	}
	walk(ns)
}

// outerHeld は呼び出し元の行（cs）がそれぞれ呼び出しの時に持っているロックを合わせる。
// 全部の呼び出し元が持つロックはそのまま、一部だけが持つロックは末尾に ? を付ける。
// それぞれ「ロック (by 呼び出し元)」の形。呼び出し元が無いか、関数でない行があれば
// （表を通した呼び出しなど）、運べるかが分からないので、全部 ? にする。
func outerHeld(cs []CallerNode) []string {
	if len(cs) == 0 {
		return nil
	}
	count := map[string]int{}
	by := map[string][]string{}
	funcs := 0
	for _, c := range cs {
		if c.Func == "" || c.Table {
			continue
		}
		funcs++
		seen := map[string]bool{}
		for _, h := range append(append([]string{}, c.Held...), c.HeldOuter...) {
			name := h
			if i := strings.Index(name, " (by "); i >= 0 {
				name = name[:i]
			}
			name = strings.TrimSuffix(name, "?")
			if seen[name] {
				continue
			}
			seen[name] = true
			count[name]++
			by[name] = append(by[name], c.Func)
		}
	}
	if len(count) == 0 {
		return nil
	}
	names := make([]string, 0, len(count))
	for n := range count {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []string
	for _, n := range names {
		s := n
		if count[n] < len(cs) || funcs < len(cs) {
			s += "?"
		}
		out = append(out, s+" (by "+strings.Join(dedupe(by[n]), ", ")+")")
	}
	return out
}
