package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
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
	Guessed bool   `json:"guessed,omitempty"`
	Text    string `json:"text,omitempty"`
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
	Capped bool   `json:"capped,omitempty"`
	Note   string `json:"note"`
	Hint   string `json:"hint,omitempty"`
}

const locksNote = "heuristic: locks are matched by the text of their argument (no aliasing), " +
	"locks taken inside callees are seen only when the callee name looks like a lock (*_lock, *_unlock, lock_*, *_trylock), " +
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
	for _, s := range body {
		out = w.exec(s, out)
	}
	w.scopes = w.scopes[:len(w.scopes)-1]
	w.exit(src.line(max(n-1, 0)), "end", out, "}")
	return &lkScan{w: w}
}

// heldNames は持ち方の集合を、ロックの名前の一覧にする（一部の道でだけなら末尾に ?）。
// scoped は guard() のロックも入れるか。
func heldNames(states lkSet, scoped bool) []string {
	count := map[string]int{}
	for _, h := range states {
		seen := map[string]bool{}
		for _, k := range h {
			if seen[k] || !scoped && strings.HasPrefix(k, "~") || strings.HasPrefix(k, lkFactMark) {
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
	s := lockScan(search.CodeLines(lines), fr.Start, fr.End, lockTableFor(e.Root))
	r := s.result()
	r.Func, r.File, r.Line, r.End = fr.Name, e.Rel(abs), fr.Start, fr.End
	if r.Func == "" {
		r.Func = word
	}
	r.Locked = strings.HasSuffix(r.Func, "_locked")
	switch {
	case r.Locked && len(r.Unheld) > 0:
		r.Hint = "the name ends in _locked: the caller holds the lock, so releasing one not taken here can be by design; `callers " + r.Func + " --held` shows what each caller holds"
	case r.Locked:
		r.Hint = "the name ends in _locked: the caller is expected to hold the lock; `callers " + r.Func + " --held` shows what each caller holds"
	case len(r.Ops) == 0:
		r.Hint = "no lock calls seen; locks taken by the callers are not visible here (`callers " + r.Func + " --held`), and lock functions with other names can be added under \"locks\" in .ctrail/config.json"
	}
	return r, nil
}

// lockScanCache は（ファイル, 関数の始まり）→ ロックを追った結果。callers --held で、
// 同じ関数の中の呼び出しを何度も引くので使い回す。
type lockScanCache struct {
	mu    sync.Mutex
	t     *lockTable
	files map[string]*guardFile
	names map[string]map[string]bool
	scans map[string]*lkScan
}

func (c *lockScanCache) heldAt(absFile string, line int) []string {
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
		s = lockScanNames(f.code, fr.Start, fr.End, c.t.withNames(c.names[absFile]))
		c.scans[key] = s
	}
	return s.heldAt(line)
}

// noteHeld は呼び出し元の木の各行（呼び出しの行）に、その行で持っているロックを付ける。
func (e *Engine) noteHeld(ns []CallerNode) {
	c := &lockScanCache{t: lockTableFor(e.Root)}
	var walk func([]CallerNode)
	walk = func(xs []CallerNode) {
		for i := range xs {
			n := &xs[i]
			if n.Func != "" && !n.Table {
				abs := e.Abs(n.File)
				n.Held = c.heldAt(abs, n.CallLine)
				for k := range n.MoreCalls {
					n.MoreCalls[k].Held = c.heldAt(abs, n.MoreCalls[k].CallLine)
				}
			}
			walk(n.Callers)
		}
	}
	walk(ns)
}
