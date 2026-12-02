package engine

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ---- 道ごとに、持っているロックを追う ----

// 文の木（lockparse.go）を前から辿り、道ごとに持っているロックの集まりを持つ。分かれ道
// （if / switch / ループ / goto）では集まりの集合が分かれ、合流点で合わさる。目安であって
// 証明ではない:
//   - 同じロックを別の式で指している（別名、引数で渡されたロック）のは見分けない
//   - 呼び出した先の関数の中で取る・放すのは、名前が *_lock / *_unlock などの形でなければ見えない
//   - ループの本体は 1 回だけ辿る。後ろへの goto（retry:）は辿らない
//   - 戻らない呼び出し（BUG()、elog(ERROR)）の後ろは道が終わったとみなす

// lkHeld は1つの道で持っているロック（並べたキー。入れ子に取ったものは重ねて持つ）。
// キーは「種類 \x00 式」。塊の終わりで放される guard() のロックは種類の前に ~ を付ける。
type lkHeld []string

func (h lkHeld) add(k string) lkHeld {
	out := append(append(lkHeld(nil), h...), k)
	sort.Strings(out)
	return out
}

func (h lkHeld) remove(k string) (lkHeld, bool) {
	for i, x := range h {
		if x == k {
			out := append(append(lkHeld(nil), h[:i]...), h[i+1:]...)
			return out, true
		}
	}
	return h, false
}

func (h lkHeld) has(k string) bool {
	for _, x := range h {
		if x == k {
			return true
		}
	}
	return false
}

// lkSet は、ある点に来うる道ごとの持ち方の集合。nil はそこに来る道が無いこと。
type lkSet []lkHeld

// lkStatesMax は、1 点で持つ持ち方の数の上限。超えたら残りを捨てて、目安だと伝える。
const lkStatesMax = 32

func lkKey(class, expr string) string { return class + "\x00" + expr }

func lkKeyName(k string) string {
	class, expr, _ := strings.Cut(k, "\x00")
	return lockName(strings.TrimPrefix(class, "~"), expr)
}

type lkJump struct {
	isSwitch   bool
	breaks     lkSet
	conts      lkSet
	entry      lkSet // switch に入ったときの持ち方（case のラベルで合流する）
	hasDefault bool
}

type lkPending struct {
	varName string
	key     string
	zeroOK  bool
	seq     int
}

// lkCallAcc は呼び出し1つ（行と名前）で見た持ち方を合わせたもの。
type lkCallAcc struct {
	line   int
	name   string
	states lkSet
}

type lkExitAcc struct {
	line   int
	kind   string
	states lkSet
	text   string
}

type lkUnheldAcc struct {
	line            int
	key             string
	lacking, states int
	text            string
}

type lkWalker struct {
	src    *lkSrc
	t      *lockTable
	gotos  map[string]lkSet
	seen   map[string]bool
	jumps  []*lkJump
	scopes [][]string // 塊ごとの、塊の終わりで放すロック
	seq    int
	pend   *lkPending

	capped, backGoto bool
	ops              []LockOp
	opSeen           map[[2]int]bool
	calls            map[[2]int]*lkCallAcc
	exits            []*lkExitAcc
	unheld           map[string]*lkUnheldAcc
	atLine           map[int]lkSet // 呼び出しの行ごとの持ち方
	stmtAt           map[int]lkSet // 文の行ごとの、文に入るときの持ち方
}

// union は持ち方の集合を合わせる。持っているロックが同じ道どうしは 1 つにまとめ、
// 条件の事実（lkFact）はどの道でも成り立つものだけを残す。
func (w *lkWalker) union(sets ...lkSet) lkSet {
	type group struct {
		locks lkHeld
		facts map[string]int // 事実 → それを持つ道の数
		n     int
	}
	var order []string
	groups := map[string]*group{}
	for _, s := range sets {
		for _, h := range s {
			var locks lkHeld
			var facts []string
			for _, x := range h {
				if strings.HasPrefix(x, lkFactMark) {
					facts = append(facts, x)
				} else {
					locks = append(locks, x)
				}
			}
			k := strings.Join(locks, "\x01")
			g := groups[k]
			if g == nil {
				if len(order) >= lkStatesMax {
					w.capped = true
					continue
				}
				g = &group{locks: locks, facts: map[string]int{}}
				groups[k] = g
				order = append(order, k)
			}
			g.n++
			for _, f := range facts {
				g.facts[f]++
			}
		}
	}
	if len(order) == 0 {
		return nil
	}
	out := make(lkSet, 0, len(order))
	for _, k := range order {
		g := groups[k]
		h := append(lkHeld(nil), g.locks...)
		for f, n := range g.facts {
			if n == g.n {
				h = append(h, f)
			}
		}
		sort.Strings(h)
		out = append(out, h)
	}
	return out
}

// lkFactMark は、持ち方の中で、通ってきた条件の事実（`!locked` が真だった）を表す印。
// `if (!locked) spin_lock(&l); ... if (!locked) spin_unlock(&l);` のように、同じ条件で
// 取る・放すを分けた道を、取ったのに放さない道と取り違えないため。
const lkFactMark = "\x02"

// 引数が変数だけの呼び出し（`IsInParallelMode()`、`need_lock(s)`）も、同じ関数の中では
// 同じ答えを返すとみなす
var reLkFactCond = regexp.MustCompile(`^[A-Za-z_]\w*(?:(?:->|\.)[A-Za-z_]\w*)*(?:\((?:[A-Za-z_&][\w.>&-]*(?:,[A-Za-z_&][\w.>&-]*)*)?\))?$`)

// factCond は条件が 1 つの変数かメンバーか呼び出し（`locked`、`!s->held`）なら、その名前と、
// 真のときにその値が 0 でないかを返す。
func factCond(cond string) (string, bool, bool) {
	c := strings.Join(strings.Fields(cond), "")
	pos := true
	for {
		u := unwrapParens(c)
		if strings.HasPrefix(u, "!") {
			pos = !pos
			u = u[1:]
		}
		if u == c {
			break
		}
		c = u
	}
	if !reLkFactCond.MatchString(c) {
		return "", false, false
	}
	return c, pos, true
}

// dropFacts は、文が事実の変数を書き換えるなら、その事実を忘れる。
func dropFacts(in lkSet, text string) lkSet {
	s := strings.Join(strings.Fields(text), "")
	if !strings.ContainsAny(s, "=&+-") {
		return in
	}
	var out lkSet
	changed := false
	for _, h := range in {
		var keep lkHeld
		for _, x := range h {
			if strings.HasPrefix(x, lkFactMark) {
				name := strings.TrimPrefix(x, lkFactMark)
				name = name[:strings.LastIndexByte(name, '=')]
				if factWritten(s, name) {
					changed = true
					continue
				}
			}
			keep = append(keep, x)
		}
		out = append(out, keep)
	}
	if !changed {
		return in
	}
	return out
}

// factWritten は s（空白を落とした文）が name か、その根の変数を書き換えるか。
func factWritten(s, name string) bool {
	root := name
	if i := strings.IndexAny(name, "-.("); i > 0 {
		root = name[:i]
	}
	for _, n := range []string{name, root} {
		for i := strings.Index(s, n); i >= 0; {
			before := byte(0)
			if i > 0 {
				before = s[i-1]
			}
			rest := s[i+len(n):]
			if !isIdentByte(before) && before != '.' && before != '>' && (rest == "" || !isIdentByte(rest[0])) {
				if before == '&' || strings.HasPrefix(rest, "++") || strings.HasPrefix(rest, "--") ||
					(i >= 2 && (s[i-2:i] == "++" || s[i-2:i] == "--")) {
					return true
				}
				if rest != "" && strings.IndexByte("+-*/%&|^", rest[0]) >= 0 && len(rest) > 1 && rest[1] == '=' {
					return true
				}
				if strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==") {
					return true
				}
			}
			j := strings.Index(s[i+1:], n)
			if j < 0 {
				break
			}
			i += 1 + j
		}
	}
	return false
}

// applyFact は、条件 name が want（"1" / "0"）だった道だけを残し、まだ事実の無い道には足す。
func applyFact(in lkSet, name, want string) lkSet {
	other := "1"
	if want == "1" {
		other = "0"
	}
	var out lkSet
	for _, h := range in {
		if h.has(lkFactMark + name + "=" + other) {
			continue
		}
		if !h.has(lkFactMark + name + "=" + want) {
			h = h.add(lkFactMark + name + "=" + want)
		}
		out = append(out, h)
	}
	return out
}

func (w *lkWalker) mapSet(in lkSet, f func(lkHeld) lkHeld) lkSet {
	out := make(lkSet, 0, len(in))
	for _, h := range in {
		out = append(out, f(h))
	}
	return w.union(out)
}

var reLkNoReturn = regexp.MustCompile(`^(?:(?:elog|ereport)\s*\(\s*(?:ERROR|FATAL|PANIC)\b|BUG\s*\(\s*\)|panic\s*\(|abort\s*\(\s*\)|` +
	`_?exit\s*\(|__builtin_unreachable\s*\(|pg_unreachable\s*\(|do_exit\s*\(|OPENSSL_die\s*\()`)

func (w *lkWalker) exec(st *lkStmt, in lkSet) lkSet {
	if st == nil {
		return in
	}
	w.seq++
	switch st.kind {
	case "block":
		w.scopes = append(w.scopes, nil)
		out := in
		for _, s := range st.body {
			out = w.exec(s, out)
		}
		return w.closeScope(out)
	case "expr":
		out := w.evalExpr(st.expr, in, true)
		if reLkNoReturn.MatchString(strings.TrimSpace(st.expr.text)) {
			return nil
		}
		return out
	case "if":
		t, f := w.evalCond(st.expr, in)
		t = w.exec(st.then, t)
		if st.els != nil {
			f = w.exec(st.els, f)
		}
		return w.union(t, f)
	case "while", "for":
		s := in
		if st.kind == "for" {
			s = w.evalExpr(st.init, s, true)
		}
		t, f := w.evalCond(st.expr, s)
		j := &lkJump{}
		w.jumps = append(w.jumps, j)
		body := w.exec(st.then, t)
		w.jumps = w.jumps[:len(w.jumps)-1]
		body = w.union(body, j.conts)
		if st.kind == "for" {
			body = w.evalExpr(st.step, body, true)
		}
		_, f2 := w.evalCond(st.expr, body)
		return w.union(f, f2, j.breaks)
	case "do":
		j := &lkJump{}
		w.jumps = append(w.jumps, j)
		body := w.exec(st.then, in)
		w.jumps = w.jumps[:len(w.jumps)-1]
		body = w.union(body, j.conts)
		_, f := w.evalCond(st.expr, body)
		return w.union(f, j.breaks)
	case "loop":
		// 繰り返しのマクロ。条件は読めないので、本体を通る道と通らない道の両方
		s := w.evalExpr(st.expr, in, true)
		j := &lkJump{}
		w.jumps = append(w.jumps, j)
		body := w.exec(st.then, s)
		w.jumps = w.jumps[:len(w.jumps)-1]
		return w.union(s, body, j.conts, j.breaks)
	case "mblock":
		s := w.evalExpr(st.expr, in, true)
		if st.guardType != "" {
			class := guardClass(st.guardType)
			k := lkKey("~"+class, lockExpr(st.guardArg))
			w.addOp(st.expr.pos, "scoped_guard", lockAcquire, k, false, st.expr.text)
			s = w.mapSet(s, func(h lkHeld) lkHeld { return h.add(k) })
			out := w.exec(st.then, s)
			return w.mapSet(out, func(h lkHeld) lkHeld { h, _ = h.remove(k); return h })
		}
		return w.exec(st.then, s)
	case "switch":
		s := w.evalExpr(st.expr, in, true)
		j := &lkJump{isSwitch: true, entry: s}
		w.jumps = append(w.jumps, j)
		// 最初の case の前には道が無い
		var body lkSet
		if st.then != nil && st.then.kind == "block" {
			w.scopes = append(w.scopes, nil)
			for _, x := range st.then.body {
				body = w.exec(x, body)
			}
			body = w.closeScope(body)
		} else {
			body = w.exec(st.then, nil)
		}
		w.jumps = w.jumps[:len(w.jumps)-1]
		out := w.union(body, j.breaks)
		if !j.hasDefault {
			out = w.union(out, s)
		}
		return out
	case "case":
		for k := len(w.jumps) - 1; k >= 0; k-- {
			if w.jumps[k].isSwitch {
				j := w.jumps[k]
				if strings.HasPrefix(w.src.s[st.pos:], "default") {
					j.hasDefault = true
				}
				return w.union(in, j.entry)
			}
		}
		return in
	case "label":
		out := w.union(in, w.gotos[st.name])
		delete(w.gotos, st.name)
		w.seen[st.name] = true
		return out
	case "goto":
		if w.seen[st.name] {
			if len(in) > 0 {
				w.backGoto = true
			}
			return nil
		}
		w.gotos[st.name] = w.union(w.gotos[st.name], in)
		return nil
	case "return":
		out := w.evalExpr(st.expr, in, true)
		w.exit(w.src.line(st.pos), "return", out, "return "+strings.TrimSpace(st.expr.text))
		return nil
	case "break", "continue":
		for k := len(w.jumps) - 1; k >= 0; k-- {
			j := w.jumps[k]
			if st.kind == "continue" && j.isSwitch {
				continue
			}
			if st.kind == "break" {
				j.breaks = w.union(j.breaks, in)
			} else {
				j.conts = w.union(j.conts, in)
			}
			break
		}
		return nil
	}
	return in
}

// closeScope は塊の終わりで、その塊の guard() で取ったロックを放す。
func (w *lkWalker) closeScope(out lkSet) lkSet {
	keys := w.scopes[len(w.scopes)-1]
	w.scopes = w.scopes[:len(w.scopes)-1]
	if len(keys) == 0 {
		return out
	}
	return w.mapSet(out, func(h lkHeld) lkHeld {
		for _, k := range keys {
			h, _ = h.remove(k)
		}
		return h
	})
}

func (w *lkWalker) exit(line int, kind string, states lkSet, text string) {
	if len(states) == 0 {
		return
	}
	for _, x := range w.exits {
		if x.line == line && x.kind == kind {
			x.states = w.union(x.states, states)
			return
		}
	}
	w.exits = append(w.exits, &lkExitAcc{line: line, kind: kind, states: states, text: clipText(strings.Join(strings.Fields(text), " "), 80)})
}

func (w *lkWalker) addOp(pos int, fn string, kind lockOpKind, key string, guessed bool, text string) {
	line := w.src.line(pos)
	if w.opSeen[[2]int{line, pos}] {
		return
	}
	w.opSeen[[2]int{line, pos}] = true
	w.ops = append(w.ops, LockOp{Line: line, Op: kind.String(), Func: fn, Lock: lkKeyName(key), Guessed: guessed,
		Text: clipText(strings.Join(strings.Fields(text), " "), 100)})
}

type lkTry struct {
	key        string
	zeroOK     bool
	start, end int // 式の中の、呼び出しの範囲
}

// evalExpr は式の中の呼び出しを順に評価して、持ち方を進める。stmt は、式が文そのもの
// （try の結果を変数に入れる形を見る）であること。
func (w *lkWalker) evalExpr(e lkExpr, in lkSet, stmt bool) lkSet {
	out, _ := w.evalCalls(e, in, false, stmt)
	return out
}

func (w *lkWalker) noteLines(e lkExpr, in lkSet) {
	if len(in) == 0 || strings.TrimSpace(e.text) == "" {
		return
	}
	a, b := w.src.line(e.pos), w.src.line(e.pos+len(e.text))
	for l := a; l <= b; l++ {
		w.stmtAt[l] = w.union(w.stmtAt[l], in)
	}
}

var reLkAssign = regexp.MustCompile(`([A-Za-z_]\w*)\s*=\s*$`)

func (w *lkWalker) evalCalls(e lkExpr, in lkSet, inCond, stmt bool) (lkSet, []lkTry) {
	w.noteLines(e, in)
	out := in
	if !inCond {
		out = dropFacts(out, e.text)
	}
	var tries []lkTry
	for _, c := range exprCalls(e.text) {
		line := w.src.line(e.pos + c.pos)
		op, ok := w.t.lookup(c.name)
		if ok && op.kind == lockQuery && (inCond || !reLkAssertWrap.MatchString(strings.Join(strings.Fields(e.text[:c.pos]), ""))) {
			ok = false // 持っているかを調べるだけ（if の条件、値として使う）
		}
		if c.name == "guard" {
			// guard(TYPE)(&lock); は、塊の終わりまでロックを持つ
			rest := strings.TrimLeft(e.text[c.close+1:], " \t\r\n")
			if strings.HasPrefix(rest, "(") && len(c.args) == 1 {
				inner := exprCalls("x" + rest)
				expr := ""
				if len(inner) > 0 && len(inner[0].args) > 0 && inner[0].pos == 0 {
					expr = lockExpr(inner[0].args[0])
				}
				k := lkKey("~"+guardClass(strings.TrimSpace(c.args[0])), expr)
				w.addOp(e.pos+c.pos, "guard", lockAcquire, k, false, e.text)
				if len(out) > 0 && len(w.scopes) > 0 {
					w.scopes[len(w.scopes)-1] = append(w.scopes[len(w.scopes)-1], k)
				}
				out = w.mapSet(out, func(h lkHeld) lkHeld { return h.add(k) })
				continue
			}
		}
		if !ok {
			if len(out) > 0 {
				w.atLine[line] = w.union(w.atLine[line], out)
				ck := [2]int{line, e.pos + c.pos}
				if a := w.calls[ck]; a != nil {
					a.states = w.union(a.states, out)
				} else {
					w.calls[ck] = &lkCallAcc{line: line, name: c.name, states: out}
				}
			}
			// ロックを持ったまま返す関数: `buf = F(...)` は buf のロックを取ったことにする
			if class, ok := w.t.returns[c.name]; ok {
				if m := reLkAssign.FindStringSubmatch(e.text[:c.pos]); m != nil && !strings.HasSuffix(strings.TrimSpace(e.text[:c.pos]), "==") {
					k := lkKey(class, lockExpr(m[1]))
					if len(out) > 0 {
						n := len(w.ops)
						w.addOp(e.pos+c.pos, c.name, lockAcquire, k, false, e.text)
						if len(w.ops) > n {
							w.ops[n].Returned = true
						}
					}
					out = w.mapSet(out, func(h lkHeld) lkHeld { return h.add(k) })
				}
			}
			continue
		}
		expr := ""
		if op.arg > 0 && op.arg <= len(c.args) {
			expr = lockExpr(c.args[op.arg-1])
		}
		kind := op.kind
		if op.unlockArg > 0 && op.unlockArg <= len(c.args) && strings.TrimSpace(c.args[op.unlockArg-1]) == op.unlockValue {
			kind = lockRelease
		}
		k := lkKey(op.class, expr)
		if kind == lockAssert || kind == lockQuery {
			// 持っていると言い切った: 同じ式のロックをもう持っている道はそのまま、ほかの道では
			// 「言い切った」印の付いたロックとして持つ
			ak := lkKey(lkAssertMark+op.class, expr)
			if len(out) > 0 {
				w.addOp(e.pos+c.pos, c.name, lockAssert, ak, false, e.text)
			}
			out = w.mapSet(out, func(h lkHeld) lkHeld {
				if heldSame(h, op.class, expr) {
					return h
				}
				return h.add(ak)
			})
			continue
		}
		if len(out) > 0 {
			w.addOp(e.pos+c.pos, c.name, kind, k, op.guessed, e.text)
		}
		if kind == lockAcquire && op.checked {
			kind = lockTry
		}
		switch kind {
		case lockAcquire:
			out = w.mapSet(out, func(h lkHeld) lkHeld { return h.add(k) })
		case lockRelease:
			lacking, n := 0, len(out)
			out = w.mapSet(out, func(h lkHeld) lkHeld {
				h2, ok := h.remove(k)
				if !ok {
					// 持っていると言い切ったロック（種類が分かっていても、分からなくても）を放す
					if h2, ok = h.remove(lkKey(lkAssertMark+op.class, expr)); !ok {
						h2, ok = h.remove(lkKey(lkAssertMark, expr))
					}
				}
				if !ok {
					lacking++
				}
				return h2
			})
			if lacking > 0 {
				w.noteUnheld(line, k, lacking, n, e.text)
			}
		case lockReleaseAll:
			out = w.mapSet(out, func(h lkHeld) lkHeld {
				var keep lkHeld
				for _, x := range h {
					if !strings.HasPrefix(x, op.class+"\x00") && !strings.HasPrefix(x, lkAssertMark+op.class+"\x00") {
						keep = append(keep, x)
					}
				}
				return keep
			})
		case lockTry:
			if inCond {
				tries = append(tries, lkTry{key: k, zeroOK: op.zeroOK, start: c.pos, end: c.close + 1})
				continue
			}
			// 文として呼んだ try は取れたとみなす。`ret = mutex_lock_interruptible(&m);` なら、
			// 次の if がその変数を見たとき、取れなかった側から外す
			out = w.mapSet(out, func(h lkHeld) lkHeld { return h.add(k) })
			if stmt {
				if m := reLkAssign.FindStringSubmatch(e.text[:c.pos]); m != nil && !strings.HasSuffix(strings.TrimSpace(e.text[:c.pos]), "==") {
					w.pend = &lkPending{varName: m[1], key: k, zeroOK: op.zeroOK, seq: w.seq}
				}
			}
		}
	}
	return out, tries
}

// heldSame は、道 h が、式 expr のロックを（どの種類としてでも）もう持っているか。
// 引数を見ないロック（irq、preempt）は種類で比べる。
func heldSame(h lkHeld, class, expr string) bool {
	for _, x := range h {
		if strings.HasPrefix(x, lkFactMark) {
			continue
		}
		c, e, _ := strings.Cut(x, "\x00")
		c = strings.TrimPrefix(strings.TrimPrefix(c, "~"), lkAssertMark)
		if expr != "" && e == expr || expr == "" && e == "" && c == class {
			return true
		}
	}
	return false
}

func (w *lkWalker) noteUnheld(line int, k string, lacking, states int, text string) {
	id := strconv.Itoa(line) + "|" + k
	if a := w.unheld[id]; a != nil {
		a.lacking += lacking
		a.states += states
		return
	}
	w.unheld[id] = &lkUnheldAcc{line: line, key: k, lacking: lacking, states: states, text: clipText(strings.Join(strings.Fields(text), " "), 100)}
}

var (
	reLkLikely  = regexp.MustCompile(`(?:un)?likely\(@\)`)
	reLkAssign2 = regexp.MustCompile(`[A-Za-z_][\w.\[\]>-]*=@`)
)

// truthMeansNonzero は、条件 cond が真のとき、cond[a:b] の値（呼び出しか変数）が 0 でないか。
// `!x`、`x == 0` は 0 のとき真、`x`、`x != 0`、`x < 0` は 0 でないとき真。
func truthMeansNonzero(cond string, a, b int) bool {
	s := strings.Join(strings.Fields(cond[:a]+"@"+cond[b:]), "")
	for {
		old := s
		s = reLkLikely.ReplaceAllString(s, "@")
		s = strings.ReplaceAll(s, "(@)", "@")
		s = strings.ReplaceAll(s, "!!@", "@")
		s = reLkAssign2.ReplaceAllString(s, "@")
		if s == old {
			break
		}
	}
	if strings.Contains(s, "!@") {
		return false
	}
	for _, z := range []string{"@==0", "0==@", "@==false", "false==@", "@==NULL", "@==0)"} {
		if strings.Contains(s, z) {
			return false
		}
	}
	return true
}

var reLkConstFalse = regexp.MustCompile(`^\s*\(*\s*(?:0|false)\s*\)*\s*$`)
var reLkConstTrue = regexp.MustCompile(`^\s*\(*\s*(?:1|true)?\s*\)*\s*$`)

// evalCond は条件を評価し、真の側と偽の側の持ち方を返す。条件の中の try は、取れた側だけで
// 持つ。条件が直前の文で try の結果を入れた変数を見ていれば、取れなかった側から外す。
func (w *lkWalker) evalCond(e lkExpr, in lkSet) (lkSet, lkSet) {
	out, tries := w.evalCalls(e, in, true, false)
	if reLkConstFalse.MatchString(e.text) {
		return nil, out
	}
	if reLkConstTrue.MatchString(e.text) {
		return out, nil // while (1)、for (;;)
	}
	t, f := out, out
	for _, tr := range tries {
		k := tr.key
		if truthMeansNonzero(e.text, tr.start, tr.end) != tr.zeroOK {
			t = w.mapSet(t, func(h lkHeld) lkHeld { return h.add(k) })
		} else {
			f = w.mapSet(f, func(h lkHeld) lkHeld { return h.add(k) })
		}
	}
	if name, pos, ok := factCond(e.text); ok {
		want := "1"
		if !pos {
			want = "0"
		}
		t = applyFact(t, name, want)
		f = applyFact(f, name, map[string]string{"1": "0", "0": "1"}[want])
	}
	if p := w.pend; len(tries) == 0 && p != nil && p.seq == w.seq-1 {
		w.pend = nil
		re := regexp.MustCompile(`\b` + regexp.QuoteMeta(p.varName) + `\b`)
		if loc := re.FindStringIndex(e.text); loc != nil {
			drop := func(h lkHeld) lkHeld { h, _ = h.remove(p.key); return h }
			if truthMeansNonzero(e.text, loc[0], loc[1]) != p.zeroOK {
				f = w.mapSet(f, drop) // 真の側で取れている
			} else {
				t = w.mapSet(t, drop)
			}
		}
	}
	return t, f
}
