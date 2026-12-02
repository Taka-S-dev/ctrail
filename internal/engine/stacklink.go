package engine

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// stacklink.go は stack の段の確かめのうち、本体の呼び出しの名前だけでは見えないもの:
// 関数を名前で渡している行（`INDIRECT_CALL_2(p->handler, tcp_v4_rcv, ...)`、`NF_HOOK(...,
// okfn)`）、引数で受けた関数を表のメンバーへ入れる登録（`open_softirq(NR, f)` が
// `vec[nr].action = f`）、フレームから消えた 1〜2 段の関数（インライン化）を挟む呼び出し。
// callers が同じ行を「via pointer」「calls it through parameter #N」と出すのと同じ読み方。

const (
	stackBridgeBodies = 60 // 2 段目まで含めて、間の関数の本体を読む数の上限
)

// nameRef は本体で name を（呼び出しの形でなく）名前で使っている行。
type nameRef struct {
	line int
	text string
}

// bodyNameRefs は定義 at の関数の本体で、name を呼び出しの形（`name(`）でなく名前で
// 使っている行を返す（関数ポインタとして渡す・入れる）。コメントと文字列は見ない。
func bodyNameRefs(abs string, defLine int, name string) []nameRef {
	sc := scopeAt(abs, defLine)
	if sc.start == 0 {
		return nil
	}
	code := search.CodeLines(sc.lines)
	body := search.BodyOpenLine(code, sc.start, sc.end)
	if body < 1 {
		body = sc.start
	}
	re := regexp.MustCompile(`(?:^|[^\w.>])` + regexp.QuoteMeta(name) + `\b\s*(.?)`)
	var out []nameRef
	for i := body; i <= sc.end && i <= len(code); i++ {
		l := code[i-1]
		if i == body {
			if j := strings.Index(l, "{"); j >= 0 {
				l = l[j+1:]
			}
		}
		for _, m := range re.FindAllStringSubmatch(l, -1) {
			if m[1] == "(" {
				continue // 呼び出し（直接の呼び出しは先に見ている）
			}
			out = append(out, nameRef{line: i, text: strings.TrimSpace(sc.lines[i-1])})
			break
		}
	}
	return out
}

// passedLink は呼び出し元の本体が callee を名前で渡しているかを見る。渡し先が関数で、
// 受けた引数を呼んでいる行が分かれば、それも書き添える。
func (s *stackCtx) passedLink(ctx context.Context, at Loc, name string, frameLine int) (StackLink, bool) {
	abs := s.e.Abs(at.File)
	refs := bodyNameRefs(abs, at.Line, name)
	if len(refs) == 0 {
		return StackLink{}, false
	}
	// 呼び出しの引数に名前で書いている行だけ（ローカルの変数に入れて呼ぶのは callees が
	// local として見る）
	var best nameRef
	var g string
	var k int
	found := false
	for _, r := range refs {
		rg, rk, ok := passedAt(callTextAround(abs, r.line), name)
		if !ok {
			continue
		}
		if !found || closer(r.line, best.line, frameLine) {
			best, g, k, found = r, rg, rk, true
		}
	}
	if !found {
		return StackLink{}, false
	}
	l := StackLink{How: "passed", File: at.File, Line: best.line, Text: best.text, Via: g}
	pcs := s.e.paramCalls(ctx, g, k, at.File)
	switch {
	case len(pcs) > 0:
		l.Note = g + " calls its parameter #" + strconv.Itoa(k) + " at " + pcs[0].file + ":" + strconv.Itoa(pcs[0].callLine)
	case len(s.e.linkageOf(ctx, g).defs) == 0:
		l.Note = "passed to the macro " + g + " (argument #" + strconv.Itoa(k) + ")"
	default:
		l.Note = "passed to " + g + " as argument #" + strconv.Itoa(k)
	}
	return l, true
}

// funcStore は関数をメンバーへ入れている所（`.conn_request = f,`、`p->poll = f;`）。
// Struct はその持ち主の型（表の初期化子から読めたときだけ）。
type funcStore struct {
	Member string
	Struct string
	File   string // root からの相対
	Line   int
}

// storesOf は関数 name をメンバーへ入れている所を、name の参照の行（索引）から集める。
// targets はメンバーへの代入を木全体で探すので、1 つのメンバーに数秒かかる。stack は
// 内側のフレームの関数が分かっているので、逆にその関数の参照から引く。
func (s *stackCtx) storesOf(ctx context.Context, name string) []funcStore {
	s.mu.Lock()
	if v, ok := s.stores[name]; ok {
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()
	var out []funcStore
	re := regexp.MustCompile(`(?:\.|->)\s*([A-Za-z_]\w*)\s*=\s*(?:\([^()]*\)\s*)?&?\s*` + regexp.QuoteMeta(name) + `\s*(?:[,;}]|$)`)
	if refs, ok := search.GtagsRawRefLines(ctx, name, s.e.Root); ok {
		for _, h := range refs {
			m := re.FindStringSubmatch(h.Text)
			if m == nil {
				continue
			}
			st := funcStore{Member: m[1], File: s.e.Rel(h.File), Line: h.Line}
			if d := declAboveIn(h.File, h.Line); d > 0 {
				if slot, ok := s.e.tableSlot(h.File, d, h.Line, name); ok {
					st.Struct = slot.Struct
				}
			}
			// 代入（`sd->backlog.poll = f;`）は、メンバーの前の式の型
			if st.Struct == "" {
				if o := reStoreOwner.FindStringSubmatch(h.Text); o != nil && o[2] == st.Member {
					if chain := splitChain(o[1]); chain != nil {
						if owner, ok, _ := s.e.chainStruct(h.File, h.Line, chain); ok {
							st.Struct = owner
						}
					}
				}
			}
			out = append(out, st)
		}
	}
	s.mu.Lock()
	s.stores[name] = out
	s.mu.Unlock()
	return out
}

// reStoreOwner はメンバーへの代入の、持ち主の式とメンバー（`sd->backlog.poll =`）。
var reStoreOwner = regexp.MustCompile(`([A-Za-z_]\w*(?:\s*(?:->|\.)\s*[A-Za-z_]\w*)*)\s*(?:->|\.)\s*([A-Za-z_]\w*)\s*=[^=]`)

// callOwner は file:line のメンバー呼び出しの受け手の型（読めなければ空）。受け手の式から
// 辿れなければ、そのメンバーの名前を持つ struct が 1 つだけならそれ（targets と同じ決め方）。
func (s *stackCtx) callOwner(file string, line int, receiver, member string) string {
	if chain := splitChain(receiver); chain != nil {
		if owner, ok, _ := s.e.chainStruct(s.e.Abs(file), line, chain); ok && owner != "" {
			return owner
		}
	}
	return s.e.uniqueOwner(member)
}

// memberLink は呼び出し元の本体のメンバー呼び出し（`p->m(...)`）のどれかが、name を
// 入れているメンバーかを見る（callees の答えを待たずに）。受け手の型と、入れている表の型が
// 両方読めて違えば数えない。どちらかが読めなければ、メンバーの名前だけで合わせたと書く。
func (s *stackCtx) memberLink(ctx context.Context, at Loc, raw []search.CalleeHit, name string, frameLine int) (StackLink, bool) {
	var ms []search.CalleeHit
	for _, h := range raw {
		if h.Indirect && h.Name != "" {
			ms = append(ms, h)
		}
	}
	if len(ms) == 0 {
		return StackLink{}, false
	}
	stores := s.storesOf(ctx, name)
	if len(stores) == 0 {
		return StackLink{}, false
	}
	if frameLine > 0 {
		sort.SliceStable(ms, func(i, j int) bool { return closer(ms[i].CallLine, ms[j].CallLine, frameLine) })
	}
	var loose *StackLink
	for _, h := range ms {
		for _, st := range stores {
			if st.Member != h.Name {
				continue
			}
			l := StackLink{How: "pointer", File: at.File, Line: h.CallLine, Text: strings.TrimSpace(h.Text), Via: "->" + h.Name,
				Note: name + " is stored in ." + h.Name + " at " + st.File + ":" + strconv.Itoa(st.Line)}
			owner := s.callOwner(at.File, h.CallLine, h.Receiver, h.Name)
			switch {
			case owner != "" && st.Struct != "" && owner == st.Struct:
				return l, true
			case owner != "" && st.Struct != "":
				continue // 別の型の表
			}
			if loose == nil {
				l.Untyped = true
				loose = &l
			}
		}
	}
	if loose != nil {
		return *loose, true
	}
	return StackLink{}, false
}

// registeredLink は、callee を引数で受け取ってメンバー m に入れる関数（`open_softirq(NR,
// net_rx_action)` → `softirq_vec[nr].action = action`）に渡している所があり、呼び出し元が
// `->m(` を呼んでいるかを見る。実行時の登録で、表の初期化子には現れない。
func (s *stackCtx) registeredLink(ctx context.Context, at Loc, raw []search.CalleeHit, name string) (StackLink, bool) {
	members := map[string]search.CalleeHit{}
	for _, h := range raw {
		if h.Indirect && h.Name != "" {
			if _, ok := members[h.Name]; !ok {
				members[h.Name] = h
			}
		}
	}
	if len(members) == 0 {
		return StackLink{}, false
	}
	// 名前の出てくる行は索引から引く（無ければ木を文字で探す）
	type site struct {
		file string
		line int
		text string
	}
	var sites []site
	if refs, ok := search.GtagsRawRefLines(ctx, name, s.e.Root); ok {
		for _, h := range refs {
			sites = append(sites, site{h.File, h.Line, h.Text})
		}
	} else if cs, _, err := search.FindCallers(ctx, name, s.e.Root, ""); err == nil {
		for _, c := range cs {
			sites = append(sites, site{c.File, c.CallLine, c.Text})
		}
	}
	tried := map[string]bool{}
	for i, st := range sites {
		if i == 200 || len(tried) > 8 || ctx.Err() != nil {
			break
		}
		g, k, ok := passedAt(st.text, name)
		if !ok {
			g, k, ok = passedAt(callTextAround(st.file, st.line), name)
		}
		if !ok || tried[g+"#"+strconv.Itoa(k)] {
			continue
		}
		tried[g+"#"+strconv.Itoa(k)] = true
		m, store, ok := s.e.paramStoredMember(ctx, g, k)
		if !ok {
			continue
		}
		h, calls := members[m]
		if !calls {
			continue
		}
		return StackLink{How: "pointer", File: at.File, Line: h.CallLine, Text: strings.TrimSpace(h.Text), Via: "->" + m,
			Note: name + " is registered by " + g + "(...) at " + s.e.Rel(st.file) + ":" + strconv.Itoa(st.line) + ", which stores it in ." + m + " at " + store}, true
	}
	return StackLink{}, false
}

// paramStoredMember は関数 fn が引数 #n をメンバーへ入れている（`x[i].m = p`、`x->m = p`）
// とき、そのメンバーの名前と行を返す。
func (e *Engine) paramStoredMember(ctx context.Context, fn string, n int) (member, at string, ok bool) {
	l := e.linkageOf(ctx, fn)
	if len(l.defs) == 0 {
		return "", "", false
	}
	def := l.defs[0]
	abs := e.Abs(def.File)
	sc := scopeAt(abs, def.Line)
	if sc.start == 0 {
		return "", "", false
	}
	p := paramName(sc.lines, sc.start, n)
	if p == "" {
		return "", "", false
	}
	re := regexp.MustCompile(`(?:->|\.)\s*([A-Za-z_]\w*)\s*=\s*(?:\([^()]*\)\s*)?` + regexp.QuoteMeta(p) + `\s*;`)
	code := search.CodeLines(sc.lines)
	for i := sc.start; i <= sc.end && i <= len(code); i++ {
		if m := re.FindStringSubmatch(code[i-1]); m != nil {
			return m[1], def.File + ":" + strconv.Itoa(i), true
		}
	}
	return "", "", false
}

// bridgeCand は、フレームから消えたかもしれない間の関数。
type bridgeCand struct {
	name     string
	def      Loc
	callLine int
	text     string
	static   bool
	via      string // 2 段目のときの 1 段目の名前
}

// bridge は、呼び出し元から 1〜2 段の関数を挟んで name に届くかを見る。見つかれば、その
// 関数がフレームから消えている（インライン化された）と読める。挟む関数は、呼び出し先と、
// 名前で渡している関数（`NF_HOOK(..., ip_rcv_finish)`）。届く形は、直接の呼び出し、名前で
// 渡す、関数ポインタのメンバー（1 段目の static な関数だけ）。
func (s *stackCtx) bridge(ctx context.Context, at Loc, cr *CalleesResult, name string, frameLine int) (StackLink, bool) {
	var cands []bridgeCand
	seen := map[string]bool{}
	for _, c := range cr.Callees {
		if c.Def == nil || c.Kind != "func" || c.Trivial || c.NotVisible || seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		cands = append(cands, bridgeCand{name: c.Name, def: *c.Def, callLine: c.CallLine, text: c.Text, static: isStaticDef(s.e.Abs(c.Def.File), c.Def.Line)})
	}
	cands = append(cands, s.passedFuncs(ctx, at, seen)...)
	// フレームの行の呼び出しを先に、次に static の関数（インライン化されやすい）
	sort.SliceStable(cands, func(i, j int) bool {
		if frameLine > 0 {
			di, dj := absInt(cands[i].callLine-frameLine) <= 1, absInt(cands[j].callLine-frameLine) <= 1
			if di != dj {
				return di
			}
		}
		return cands[i].static && !cands[j].static
	})
	bodies := 0
	reach := func(c bridgeCand, members bool) (string, bool) {
		bodies++
		raw := s.rawCallees(ctx, c.def)
		for _, x := range raw {
			if !x.Indirect && x.Name == name {
				return "calls " + name + " at " + c.def.File + ":" + strconv.Itoa(x.CallLine), true
			}
		}
		if refs := bodyNameRefs(s.e.Abs(c.def.File), c.def.Line, name); len(refs) > 0 {
			return "passes " + name + " by name at " + c.def.File + ":" + strconv.Itoa(refs[0].line), true
		}
		if !members {
			return "", false
		}
		if l, ok := s.memberLink(ctx, c.def, raw, name, 0); ok {
			return "calls " + name + " through " + l.Via + " at " + c.def.File + ":" + strconv.Itoa(l.Line), true
		}
		return "", false
	}
	stop := func() bool {
		return bodies >= stackBridgeBodies || time.Now().After(s.deadline) || ctx.Err() != nil
	}
	found := func(c bridgeCand, how string) StackLink {
		via := c.name
		if c.via != "" {
			via = c.via + " -> " + c.name
		}
		return StackLink{How: "bridge", Via: via, File: at.File, Line: c.callLine, Text: c.text,
			Note: via + " (not in the stack) " + how + "; probably inlined, or the frame was left out"}
	}
	for i, c := range cands {
		if i == stackBridgeFanout || stop() {
			break
		}
		if how, ok := reach(c, c.static); ok {
			return found(c, how), true
		}
	}
	// 2 段目: 1 段目の static な関数（インライン化されやすい）か名前で渡された関数の呼び出し先
	// のうち、static な関数だけ（索引だけを引く）
	for i, c := range cands {
		if i == stackBridgeFanout || stop() {
			break
		}
		if !c.static {
			continue
		}
		for _, x := range s.rawCallees(ctx, c.def) {
			if x.Indirect || seen[x.Name] || stop() {
				continue
			}
			seen[x.Name] = true
			l := s.e.linkageOf(ctx, x.Name)
			if len(l.defs) != 1 || !l.defs[0].Static {
				continue
			}
			d := l.defs[0]
			c2 := bridgeCand{name: x.Name, def: Loc{File: d.File, Line: d.Line}, callLine: c.callLine, text: c.text, static: true, via: c.name}
			if how, ok := reach(c2, false); ok {
				return found(c2, how), true
			}
		}
	}
	return StackLink{}, false
}

// passedFuncs は定義 at の関数の本体で、関数の名前を引数として渡している所（`NF_HOOK(...,
// ip_rcv_finish)`）の、その関数。seen にあるものは外す。
func (s *stackCtx) passedFuncs(ctx context.Context, at Loc, seen map[string]bool) []bridgeCand {
	abs := s.e.Abs(at.File)
	sc := scopeAt(abs, at.Line)
	if sc.start == 0 {
		return nil
	}
	code := search.CodeLines(sc.lines)
	var out []bridgeCand
	for i := sc.start; i <= sc.end && i <= len(code); i++ {
		for _, n := range argNames(code[i-1]) {
			if seen[n] || cKeyword[n] || sc.isLocal(n) {
				continue
			}
			seen[n] = true
			l := s.e.linkageOf(ctx, n)
			if len(l.defs) != 1 {
				continue
			}
			d := l.defs[0]
			// 名前で渡された関数は 2 段目まで開く（static と同じ扱い）
			out = append(out, bridgeCand{name: n, def: Loc{File: d.File, Line: d.Line}, callLine: i, text: strings.TrimSpace(sc.lines[i-1]), static: true})
			if len(out) == 8 {
				return out
			}
		}
	}
	return out
}

// argNames は行の中で、引数として渡している名前（前が `(` か `,` か行頭、後が `,` か `)`）。
func argNames(line string) []string {
	var out []string
	for _, m := range reStackWord.FindAllStringIndex(line, -1) {
		before := strings.TrimRight(line[:m[0]], " \t")
		after := strings.TrimLeft(line[m[1]:], " \t")
		if before != "" && !strings.HasSuffix(before, "(") && !strings.HasSuffix(before, ",") {
			continue
		}
		if after != "" && after[0] != ',' && after[0] != ')' {
			continue
		}
		out = append(out, line[m[0]:m[1]])
	}
	return out
}

// runtimeRegisteredLink は、呼び出し元がポインタを通して呼んでいて（->m(...)、関数の中の
// 関数ポインタの変数）、name が実行時の登録で関数ポインタに入れられているとき、その
// つながりを返す。登録は、name を引数に受け取ってメンバーへ入れる関数かマクロ
// （INIT_WORK の (_work)->func = (_func)）に渡すこと。別の関数へそのまま渡すもの
// （kthread_run → kthread_create_on_node → ... create->threadfn = threadfn）も数段辿る。
// 入れたメンバーと呼び出し元のポインタは突き合わせていないので Untyped にする。
func (s *stackCtx) runtimeRegisteredLink(ctx context.Context, at Loc, cr *CalleesResult, name string, frameLine int) (StackLink, bool) {
	type ptrCall struct {
		label, text string
		line        int
	}
	var calls []ptrCall
	for _, ic := range cr.Indirect {
		calls = append(calls, ptrCall{ptrLabel(ic), ic.Text, ic.CallLine})
	}
	for _, c := range cr.Callees {
		if c.Kind == "local" && c.Defs == 0 {
			calls = append(calls, ptrCall{c.Name, c.Text, c.CallLine})
		}
	}
	if len(calls) == 0 {
		return StackLink{}, false
	}
	pick := calls[0]
	for _, c := range calls[1:] {
		if frameLine > 0 && closer(c.line, pick.line, frameLine) {
			pick = c
		}
	}
	var sites []Loc
	var texts []string
	if refs, ok := search.GtagsRawRefLines(ctx, name, s.e.Root); ok {
		for _, h := range refs {
			sites, texts = append(sites, Loc{File: h.File, Line: h.Line}), append(texts, h.Text)
		}
	} else if cs, _, err := search.FindCallers(ctx, name, s.e.Root, ""); err == nil {
		for _, c := range cs {
			sites, texts = append(sites, Loc{File: c.File, Line: c.CallLine}), append(texts, c.Text)
		}
	}
	tried := map[string]bool{}
	for i, st := range sites {
		if i == 200 || len(tried) > 8 || ctx.Err() != nil {
			break
		}
		g, k, ok := passedAt(texts[i], name)
		if !ok {
			g, k, ok = passedAt(callTextAround(st.File, st.Line), name)
		}
		key := g + "#" + strconv.Itoa(k)
		if !ok || tried[key] {
			continue
		}
		tried[key] = true
		if !s.e.registersParam(ctx, g, k, 0) {
			continue
		}
		return StackLink{How: "pointer", File: at.File, Line: pick.line, Text: strings.TrimSpace(pick.text), Via: pick.label, Untyped: true,
			Note: name + " is registered at run time by " + g + "(...) at " + s.e.Rel(st.File) + ":" + strconv.Itoa(st.Line) + "; that it lands in " + pick.label + " is assumed, not matched"}, true
	}
	return StackLink{}, false
}

// reMemberStoreOf は、名前 p をメンバーへ入れる所（`->func = (p)`、`.fn = p`）を作る。
func reMemberStoreOf(p string) *regexp.Regexp {
	return regexp.MustCompile(`(?:->|\.)\s*[A-Za-z_]\w*\s*=\s*(?:\([^()]*\)\s*)?\(?\s*` + regexp.QuoteMeta(p) + `\s*\)?\s*[;,)]?`)
}

// registersParam は、関数かマクロ fn が引数 #n（1 始まり）をメンバーへ入れるか。そのまま
// 別の関数かマクロへ渡すなら、6 段まで辿る（INIT_DELAYED_WORK は 4 段のマクロ）。
func (e *Engine) registersParam(ctx context.Context, fn string, n, depth int) bool {
	if depth > 6 || ctx.Err() != nil || fn == "" {
		return false
	}
	if _, _, ok := e.paramStoredMember(ctx, fn, n); ok {
		return true
	}
	d, err := e.Definition(ctx, fn, "", "")
	if err != nil {
		return false
	}
	for i, h := range d.Hits {
		if i == 3 {
			break
		}
		abs := e.Abs(h.File)
		if m, ok := macroAt(abs, h.Line); ok && m.Func {
			if n < 1 || n > len(m.Params) {
				continue
			}
			p := m.Params[n-1]
			if reMemberStoreOf(p).MatchString(m.Body) {
				return true
			}
			if g, k, ok := passedAt(m.Body, p); ok && e.registersParam(ctx, g, k, depth+1) {
				return true
			}
			continue
		}
		sc := scopeAt(abs, h.Line)
		if sc.start == 0 {
			continue
		}
		p := paramName(sc.lines, sc.start, n)
		if p == "" {
			continue
		}
		code := search.CodeLines(sc.lines)
		for ln := sc.start; ln <= sc.end && ln <= len(code); ln++ {
			if !strings.Contains(code[ln-1], p) {
				continue
			}
			if g, k, ok := passedAt(code[ln-1], p); ok && g != fn && e.registersParam(ctx, g, k, depth+1) {
				return true
			}
		}
	}
	return false
}
