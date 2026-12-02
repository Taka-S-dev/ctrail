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

// ---- exits ----

// 1 つの関数の抜け道（エラーのときの道と後始末）。return と goto を条件付きで並べ、
// goto の行き先のラベルごとに、そこから関数の終わりまでに実行する文（ラベルの間は
// 落ちて続く）と、どの goto から来るかを出す。「エラーの道のどれでも資源を返して
// いるか」を本体を読み通さずに確かめるため。
//
// 確保と解放の組（malloc/free、mutex_lock/mutex_unlock など）の表を持ち、確保の後に
// 対の解放を通らずに抜ける道に印を付ける。コンパイルしないので推測（文の行の順と、
// 実行の条件の文字列だけで見ている）。確保の失敗を調べる道（`if (!p) return`）と、
// 確保したものを返す道（`return p`）は数えない。

// DefaultPairs は確保と解放の組の既定の表。"確保:解放" で、| で名前を並べ、* は両側で
// 同じ語幹に合う（"*_new:*_free" は BIO_new と BIO_free）。--pair で足せる。
var DefaultPairs = []string{
	"malloc|calloc|realloc|strdup|strndup:free",
	"kmalloc|kzalloc|kcalloc|kmalloc_array|kmalloc_obj|kzalloc_obj|kmalloc_objs|kzalloc_objs|kstrdup|kmemdup|kvmalloc|kvzalloc|vmalloc|vzalloc:kfree|kvfree|vfree",
	"kmem_cache_alloc|kmem_cache_zalloc:kmem_cache_free",
	"__get_free_page|__get_free_pages|get_zeroed_page:free_page|free_pages",
	"alloc_page|alloc_pages:__free_page|__free_pages|put_page",
	"alloc_skb|__alloc_skb|netdev_alloc_skb|dev_alloc_skb:kfree_skb|consume_skb|dev_kfree_skb|dev_kfree_skb_any",
	"ioremap:iounmap",
	"request_irq|request_threaded_irq:free_irq",
	"dma_alloc_coherent:dma_free_coherent",
	"palloc|palloc0|palloc_extended|pstrdup|pnstrdup|psprintf|MemoryContextAlloc|MemoryContextAllocZero:pfree",
	"pg_malloc|pg_malloc0|pg_strdup:pg_free|free",
	"AllocateFile:FreeFile",
	"AllocateDir:FreeDir",
	"OpenTransientFile|OpenTransientFilePerm:CloseTransientFile",
	"OpenPipeStream:ClosePipeStream",
	"PathNameOpenFile|PathNameOpenFilePerm|OpenTemporaryFile:FileClose",
	"table_open|try_table_open|relation_open|try_relation_open:table_close|relation_close",
	"index_open:index_close",
	"systable_beginscan:systable_endscan",
	"table_beginscan|table_beginscan_catalog|heap_beginscan:table_endscan|heap_endscan",
	"index_beginscan:index_endscan",
	"SPI_connect:SPI_finish",
	"AllocSetContextCreate|AllocSetContextCreateInternal|GenerationContextCreate|SlabContextCreate:MemoryContextDelete",
	"hash_create:hash_destroy",
	"CreateExecutorState:FreeExecutorState",
	"ReadBuffer|ReadBufferExtended:ReleaseBuffer|UnlockReleaseBuffer",
	"OPENSSL_malloc|OPENSSL_zalloc|OPENSSL_strdup:OPENSSL_free|OPENSSL_clear_free",
	"*_new:*_free",
	"*_alloc:*_free",
	"alloc_*:free_*",
	"*_create:*_destroy",
	"*_register:*_unregister",
	"register_*:unregister_*",
	"Allocate*:Free*",
	"Open*:Close*",
	"*_open:*_close",
	"*_get:*_put",
	"get_*:put_*",
	"open|openat:close",
	"fopen:fclose",
	"opendir:closedir",
	"*_lock:*_unlock",
	"*_lock_irq:*_unlock_irq",
	"*_lock_irqsave:*_unlock_irqrestore",
	"*_lock_bh:*_unlock_bh",
	"down_read:up_read",
	"down_write:up_write",
	"LWLockAcquire:LWLockRelease",
	"SpinLockAcquire:SpinLockRelease",
}

type ExitsOptions struct {
	Word  string
	File  string
	Line  int
	Pairs []string // DefaultPairs に足す組
}

// ExitStmt は関数を抜ける 1 か所（return、goto、関数の終わりまで落ちる所）。
type ExitStmt struct {
	Line  int      `json:"line"`
	Kind  string   `json:"kind"` // return / goto / end
	Text  string   `json:"text"`
	Label string   `json:"label,omitempty"` // goto の行き先
	When  []string `json:"when,omitempty"`
	Cond  *Cond    `json:"cond,omitempty"`
	// InLabel は、後始末の中（そのラベルの下）にあること
	InLabel string `json:"in_label,omitempty"`
}

// ExitLabel は goto の行き先のラベルと、その下の後始末。
type ExitLabel struct {
	Name  string `json:"name"`
	Line  int    `json:"line"`
	Gotos []int  `json:"gotos"` // ここへ来る goto の行
	// FromAbove は、上の文から落ちてきてもここに来ること（直前が return や goto でない）
	FromAbove bool       `json:"from_above,omitempty"`
	Stmts     []LineText `json:"stmts"` // 次のラベルまでの文
	More      int        `json:"more,omitempty"`
	// FallsTo は、終わりまで来ると落ちて続く次のラベル
	FallsTo string `json:"falls_to,omitempty"`
	// Comment はラベルのすぐ上のコメント（「ここでは解放しない」のような後始末の決まりが
	// 書かれていることが多い）
	Comment string `json:"comment,omitempty"`
}

// LineText は行とその文。
type LineText struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Acquire は組の表に合う確保の呼び出し。
type Acquire struct {
	Line    int      `json:"line"`
	Call    string   `json:"call"`
	Var     string   `json:"var,omitempty"` // 入れた先（p = malloc）か、1 つ目の引数（mutex_lock(&m)）
	Release []string `json:"release"`
	When    []string `json:"when,omitempty"`
	// KeptIn は、確保したものを関数の外から来た物（引数、グローバル、ここで確保していない物）の
	// メンバーに入れたこと。その物が持ち主なので、入れた後に抜ける道には印を付けない
	KeptIn string `json:"kept_in,omitempty"`
	// assigned は、確保したものを = で受けたこと（文の頭の呼び出しの 1 つ目の引数ではない）
	assigned bool
}

// Leak は確保の後に、対の解放を通らずに抜けるように見える道。
type Leak struct {
	Exit    int    `json:"exit"` // 抜ける行（return、goto、関数の終わり）
	Kind    string `json:"kind"`
	Label   string `json:"label,omitempty"`
	Acquire int    `json:"acquire"`
	Call    string `json:"call"`
	Var     string `json:"var,omitempty"`
	Release string `json:"release"`
}

type ExitsResult struct {
	Func     string      `json:"func"`
	File     string      `json:"file"`
	Line     int         `json:"line"`
	End      int         `json:"end"`
	Exits    []ExitStmt  `json:"exits"`
	Labels   []ExitLabel `json:"labels"`
	Acquires []Acquire   `json:"acquires,omitempty"`
	Leaks    []Leak      `json:"leaks"`
	Pairs    []string    `json:"pairs"`
	Note     string      `json:"note"`
	Hint     string      `json:"hint,omitempty"`
}

const exitsLabelStmts = 30

const exitsNote = "acquire/release pairing is a heuristic: it reads lines in order and the [when] conditions, not real control flow; a flag means look, not a proven leak"

// pairRule は組の表の 1 行を読んだもの。
type pairRule struct {
	acq  []*regexp.Regexp
	rel  []string
	wild bool
}

func parsePairs(specs []string) ([]pairRule, error) {
	var out []pairRule
	for _, s := range specs {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		a, r, ok := strings.Cut(s, ":")
		if !ok || a == "" || r == "" {
			return nil, errors.New("pair " + strconv.Quote(s) + " is not ACQUIRE:RELEASE")
		}
		var p pairRule
		for _, n := range strings.Split(a, "|") {
			n = strings.TrimSpace(n)
			if strings.Contains(n, "*") {
				p.wild = true
			}
			re, err := regexp.Compile("^" + strings.ReplaceAll(regexp.QuoteMeta(n), `\*`, `(\w+)`) + "$")
			if err != nil {
				return nil, err
			}
			p.acq = append(p.acq, re)
		}
		for _, n := range strings.Split(r, "|") {
			p.rel = append(p.rel, strings.TrimSpace(n))
		}
		out = append(out, p)
	}
	return out, nil
}

// match は name が確保の名前なら、対の解放の名前を返す。
func (p pairRule) match(name string) []string {
	for _, re := range p.acq {
		m := re.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		stem := ""
		if len(m) > 1 {
			stem = m[1]
		}
		var rel []string
		for _, r := range p.rel {
			rel = append(rel, strings.ReplaceAll(r, "*", stem))
		}
		return rel
	}
	return nil
}

var exitsNotCall = map[string]bool{"if": true, "while": true, "for": true, "switch": true, "sizeof": true, "return": true, "_Alignof": true, "typeof": true, "__typeof__": true}

// Exits は関数の return と goto を条件付きで、ラベルごとの後始末と、確保の後に解放を
// 通らないように見える道を返す。
func (e *Engine) Exits(ctx context.Context, o ExitsOptions) (ExitsResult, error) {
	file, line := o.File, o.Line
	if file == "" || line < 1 {
		if o.Word == "" {
			return ExitsResult{}, errors.New("pass a function name, or file and line")
		}
		loc, err := e.ResolveFunc(ctx, o.Word)
		if err != nil {
			return ExitsResult{}, err
		}
		file, line = loc.File, loc.Line
	}
	rules, err := parsePairs(append(append([]string(nil), DefaultPairs...), o.Pairs...))
	if err != nil {
		return ExitsResult{}, err
	}
	abs := e.Abs(file)
	toks, fr, ok := funcTokens(abs, line)
	if !ok {
		return ExitsResult{}, errors.New("no function found around " + e.Rel(abs) + ":" + strconv.Itoa(line))
	}
	lines, _ := search.CachedLines(abs)
	code := search.CodeLines(lines)
	res := ExitsResult{Func: fr.Name, File: e.Rel(abs), Line: fr.Start, End: fr.End, Exits: []ExitStmt{}, Labels: []ExitLabel{}, Leaks: []Leak{}, Note: exitsNote}
	res.Pairs = append(append(res.Pairs, DefaultPairs...), o.Pairs...)

	// 本体の { から最後の } まで
	open := -1
	for i, t := range toks {
		if isPunct(t, "{") {
			open = i
			break
		}
	}
	if open < 0 {
		return res, errors.New("no body found for " + fr.Name)
	}
	body := toks[open+1:]
	if n := len(body); n > 0 && isPunct(body[n-1], "}") {
		body = body[:n-1]
	}
	closeLine := fr.End

	// 文の始まり: ; { } の後と、ラベルの : の後
	isStart := func(i int) bool {
		if i == 0 {
			return true
		}
		p := body[i-1]
		return isPunct(p, ";") || isPunct(p, "{") || isPunct(p, "}") || isPunct(p, ":") && i >= 2 && body[i-2].Kind == 'i' && labelAt(body, i-2)
	}
	stmtEnd := func(i int) int {
		depth := 0
		for k := i; k < len(body); k++ {
			switch {
			case isPunct(body[k], "("), isPunct(body[k], "{"), isPunct(body[k], "["):
				depth++
			case isPunct(body[k], ")"), isPunct(body[k], "}"), isPunct(body[k], "]"):
				depth--
			case isPunct(body[k], ";") && depth <= 0:
				return k
			}
		}
		return len(body) - 1
	}
	// lastStmtExits は位置 i（ラベルや } の前）の直前の文が、無条件の return / goto か
	lastStmtExits := func(i int) bool {
		k := i - 1
		if k < 0 || !isPunct(body[k], ";") {
			return false
		}
		s := k - 1
		depth := 0
		for ; s >= 0; s-- {
			switch {
			case isPunct(body[s], ")"), isPunct(body[s], "]"):
				depth++
			case isPunct(body[s], "("), isPunct(body[s], "["):
				depth--
			}
			if depth == 0 && isStart(s) {
				break
			}
		}
		if s < 0 {
			return false
		}
		w := body[s].Text
		return body[s].Kind == 'i' && (w == "return" || w == "goto")
	}

	var exits []ExitStmt
	var labels []ExitLabel
	labelIdx := map[string]int{}
	var labelTok []int
	type call struct {
		line int
		name string
		arg  string
		i    int
	}
	var calls []call
	type assign struct {
		line     int
		lhs, rhs string
	}
	var assigns []assign
	for i := 0; i < len(body); i++ {
		t := body[i]
		if t.Kind != 'i' {
			if isPunct(t, "=") && i > 0 && i+1 < len(body) && !isPunct(body[i+1], "=") && !strings.ContainsAny(body[i-1].Text, "=!<>+-*/%&|^") {
				lhs := lhsExpr(body, i)
				end := stmtEnd(i)
				if lhs != "" && end > i+1 {
					assigns = append(assigns, assign{line: t.Line, lhs: lhs, rhs: normArg(tokText(body[i+1 : end]))})
				}
			}
			continue
		}
		switch {
		case t.Text == "return":
			exits = append(exits, ExitStmt{Line: t.Line, Kind: "return", Text: stmtSource(lines, t.Line, body[stmtEnd(i)].Line, "return")})
		case t.Text == "goto" && i+1 < len(body) && body[i+1].Kind == 'i':
			exits = append(exits, ExitStmt{Line: t.Line, Kind: "goto", Label: body[i+1].Text, Text: "goto " + body[i+1].Text + ";"})
		case labelAt(body, i) && isStart(i):
			labelIdx[t.Text] = len(labels)
			labels = append(labels, ExitLabel{Name: t.Text, Line: t.Line, Gotos: []int{}, Stmts: []LineText{}})
			labelTok = append(labelTok, i)
		case i+1 < len(body) && isPunct(body[i+1], "(") && !isMemberTok(body, i) && !exitsNotCall[t.Text]:
			cl := closeParen(body, i+1)
			calls = append(calls, call{line: t.Line, name: t.Text, arg: normArg(tokText(firstArg(body, i+1, cl))), i: i})
		}
	}
	// 関数の終わりまで落ちる（最後の文が return でない）
	if !lastStmtExits(len(body)) {
		exits = append(exits, ExitStmt{Line: closeLine, Kind: "end", Text: "} (falls off the end)"})
	}

	// ラベルの下の文と、落ちて続く先
	for k := range labels {
		lb := &labels[k]
		lb.FromAbove = !lastStmtExits(labelTok[k])
		lb.Comment = commentAbove(lines, lb.Line)
		to := closeLine - 1
		if k+1 < len(labels) {
			to = labels[k+1].Line - 1
			if !lastStmtExits(labelTok[k+1]) {
				lb.FallsTo = labels[k+1].Name
			}
		}
		for ln := lb.Line; ln <= to && ln <= len(lines); ln++ {
			c := strings.TrimSpace(code[ln-1])
			if ln == lb.Line {
				// ラベルの行の、: の後ろ
				if j := strings.Index(c, ":"); j >= 0 {
					c = strings.TrimSpace(c[j+1:])
				}
			}
			if c == "" || strings.Trim(c, "{}; \t") == "" || strings.HasPrefix(c, "#") {
				continue
			}
			text := strings.TrimSpace(lines[ln-1])
			if ln == lb.Line {
				if j := strings.Index(text, ":"); j >= 0 {
					text = strings.TrimSpace(text[j+1:])
				}
			}
			if len(lb.Stmts) == exitsLabelStmts {
				lb.More++
				continue
			}
			lb.Stmts = append(lb.Stmts, LineText{Line: ln, Text: clipText(text, 120)})
		}
	}
	var g guardCache
	locs := make([]Loc, len(exits))
	for i := range exits {
		x := &exits[i]
		if x.Kind != "end" {
			x.When = g.atWord(abs, x.Line, x.Kind)
		}
		if x.Kind == "goto" {
			if k, ok := labelIdx[x.Label]; ok {
				labels[k].Gotos = append(labels[k].Gotos, x.Line)
			}
		}
		for k := len(labels) - 1; k >= 0; k-- {
			if labels[k].Line <= x.Line {
				x.InLabel = labels[k].Name
				break
			}
		}
		locs[i] = Loc{File: res.File, Line: x.Line}
	}
	for i, c := range e.condNotes(ctx, locs) {
		exits[i].Cond = c
	}
	res.Exits, res.Labels = exits, labels

	// 確保と解放
	called := map[string]bool{}
	for _, c := range calls {
		called[c.name] = true
	}
	var acqs []Acquire
	type rel struct {
		line int
		name string
		arg  string
		when []string
	}
	var rels []rel
	relNames := map[string]bool{}
	for _, c := range calls {
		for _, r := range rules {
			rn := r.match(c.name)
			if rn == nil {
				continue
			}
			if r.wild {
				any := false
				for _, n := range rn {
					any = any || called[n]
				}
				if !any {
					break // この関数では対の解放を呼んでいない。名前が合っただけの取り出し
				}
			}
			v, assigned, ok := acquireVar(body, c.i, c.arg, isStart)
			if !ok {
				break
			}
			acqs = append(acqs, Acquire{Line: c.line, Call: c.name, Var: v, Release: rn, When: g.atWord(abs, c.line, c.name), assigned: assigned})
			for _, n := range rn {
				relNames[n] = true
			}
			break
		}
	}
	for _, c := range calls {
		if relNames[c.name] || reDisposer.MatchString(c.name) {
			rels = append(rels, rel{line: c.line, name: c.name, arg: c.arg, when: g.atWord(abs, c.line, c.name)})
		}
	}
	// cleanup は goto の行き先から、落ちて続く先と、後始末の中の goto の先も含めた行の範囲。
	// 後始末の中の `if (err) goto free_q;` も辿る（解放を見落として印を付けすぎないよう、
	// 通るかもしれない後始末は通ったとみなす）
	cleanup := func(label string) [][2]int {
		var out [][2]int
		seen := map[string]bool{}
		todo := []string{label}
		for len(todo) > 0 {
			label, todo = todo[0], todo[1:]
			k, ok := labelIdx[label]
			if !ok || seen[label] {
				continue
			}
			seen[label] = true
			lb := labels[k]
			to := closeLine
			if k+1 < len(labels) {
				to = labels[k+1].Line - 1
			}
			out = append(out, [2]int{lb.Line, to})
			if lb.FallsTo != "" {
				todo = append(todo, lb.FallsTo)
			}
			for _, x := range exits {
				if x.Kind == "goto" && x.Line >= lb.Line && x.Line <= to {
					todo = append(todo, x.Label)
				}
			}
		}
		return out
	}
	// 確保したものをメンバーに入れた先の物（`rel->rd_rel = relform`、`p->buf = malloc(n)` の
	// rel と p）。ここで確保した物なら、その物を放す道で一緒に放れるとみなし、外から来た物
	// （引数、グローバル、配列の要素）なら持ち主はその物なので、入れた後には印を付けない。
	// 入れ方（確保をそのまま入れるか、変数に受けてから入れるか）で答えを変えない
	acqOf := map[string]Acquire{}
	for _, a := range acqs {
		if a.Var != "" && a.assigned && !memberPath(a.Var) {
			acqOf[a.Var] = a
		}
	}
	type holder struct {
		root string
		path string // 入れた先のメンバー（`rel->rd_rel`）
		line int    // 入れた行（直接の確保なら確保の行）
	}
	holderOf := func(a Acquire) (holder, bool) {
		if !a.assigned {
			return holder{}, false
		}
		if memberPath(a.Var) {
			return holder{root: pathRoot(a.Var), path: a.Var, line: a.Line}, true
		}
		for _, s := range assigns {
			if s.rhs == a.Var && s.line > a.Line && memberPath(s.lhs) {
				return holder{root: pathRoot(s.lhs), path: s.lhs, line: s.line}, true
			}
		}
		return holder{}, false
	}
	managed := map[int]bool{} // 外の物に入れたが、この関数が後始末で放す確保（acqs の番号）
	for i := range acqs {
		if h, ok := holderOf(acqs[i]); ok {
			// この関数がどこかでそのメンバーを放しているなら、持ち主はこの関数（後始末で
			// 放す決まり）なので、外の物に預けたとはみなさない
			freesIt := false
			for _, r := range rels {
				if (r.arg == h.path || r.arg == acqs[i].Var) && (containsStr(acqs[i].Release, r.name) || reDisposer.MatchString(r.name)) {
					freesIt = true
				}
			}
			if _, local := acqOf[h.root]; !local {
				if freesIt {
					managed[i] = true
				} else {
					acqs[i].KeptIn = h.root
				}
			}
		}
	}
	res.Acquires = acqs
	// releasedOn は v（確保したもの、その持ち主）が、after の後から抜ける所 x までの道か
	// 後始末で放されるか、別の変数へ渡されるか。names は対の解放の名前
	releasedOn := func(v string, names []string, after int, x ExitStmt, cl [][2]int) bool {
		for _, r := range rels {
			// 表の解放のほか、確保したものをそのまま渡す後始末の関数（SSL_SESSION_free(dest)、
			// iput(inode)）も解放とみなす。型ごとの解放は表に書ききれない
			byName := containsStr(names, r.name)
			if !byName && (v == "" || !reDisposer.MatchString(r.name)) || v != "" && r.arg != v {
				continue
			}
			if r.line > after && r.line < x.Line && onPath(r.when, x.When, v) || inRanges(cl, r.line) {
				return true
			}
		}
		for _, s := range assigns {
			if v != "" && s.rhs == v && !memberPath(s.lhs) && s.line > after && (s.line < x.Line || inRanges(cl, s.line)) {
				return true // 別の変数に渡した（持ち主が移る）
			}
		}
		return false
	}
	for _, x := range exits {
		var cl [][2]int
		if x.Kind == "goto" {
			cl = cleanup(x.Label)
		}
		for ai, a := range acqs {
			if a.Line >= x.Line || !whenPrefix(a.When, x.When) {
				continue
			}
			h, held := holderOf(a)
			stored := held && (h.line < x.Line || inRanges(cl, h.line))
			if a.KeptIn != "" && stored {
				continue // 外から来た物のメンバーに入れた後
			}
			if managed[ai] && stored && x.Kind == "return" && !reErrorReturn.MatchString(x.Text) {
				continue // 外の物に預けて成功で返す（失敗の道でだけ放す決まり）
			}
			if x.Kind == "return" && a.Var != "" && wordIndex(x.Text, a.Var) >= 0 {
				continue // 確保したものを返す
			}
			if failCheck(a, x.When) {
				continue // 確保に失敗したときの道
			}
			released := releasedOn(a.Var, a.Release, a.Line, x, cl)
			if !released && stored {
				// ここで確保した物のメンバーに入れた: その物を放すか返せば一緒に放れる
				owner := acqOf[h.root]
				released = releasedOn(h.root, owner.Release, owner.Line, x, cl) ||
					x.Kind == "return" && wordIndex(x.Text, h.root) >= 0
			}
			if !released {
				res.Leaks = append(res.Leaks, Leak{Exit: x.Line, Kind: x.Kind, Label: x.Label, Acquire: a.Line, Call: a.Call, Var: a.Var, Release: strings.Join(a.Release, "|")})
			}
		}
	}
	sort.SliceStable(res.Leaks, func(i, j int) bool { return res.Leaks[i].Exit < res.Leaks[j].Exit })
	if len(labels) == 0 && len(exits) <= 1 {
		res.Hint = "one way out and no goto labels"
	}
	return res, nil
}

// labelAt は body[i] が goto の行き先のラベル（名前の後ろに : が 1 つ）か。
func labelAt(body []search.CTok, i int) bool {
	if body[i].Kind != 'i' || i+1 >= len(body) || !isPunct(body[i+1], ":") {
		return false
	}
	if i+2 < len(body) && isPunct(body[i+2], ":") {
		return false // C++ の ::
	}
	if body[i].Text == "default" || i > 0 && body[i-1].Kind == 'i' && body[i-1].Text == "case" {
		return false
	}
	return true
}

// lhsExpr は body[eq] の = の左の、名前とメンバーの並び（p、old.bh、s->buf）。
func lhsExpr(body []search.CTok, eq int) string {
	k := eq - 1
	for k >= 0 {
		t := body[k]
		switch {
		case t.Kind == 'i', isPunct(t, "."):
		case isPunct(t, ">") && k > 0 && isPunct(body[k-1], "-"):
			k--
		default:
			goto done
		}
		k--
	}
done:
	if k+1 >= eq {
		return ""
	}
	// 宣言（char *p = ...、struct foo *f = ...）は最後の名前だけ
	ts := body[k+1 : eq]
	var b strings.Builder
	for i, t := range ts {
		if t.Kind == 'i' && i+1 < len(ts) && ts[i+1].Kind == 'i' {
			b.Reset()
			continue
		}
		b.WriteString(t.Text)
	}
	return b.String()
}

// acquireVar は確保の呼び出しで手に入れたものの名前。p = malloc(n) なら p、文の頭の
// 呼び出し（mutex_lock(&m)）なら 1 つ目の引数。引数の中や return の式の中の確保は数えない。
func acquireVar(body []search.CTok, i int, arg string, isStart func(int) bool) (v string, assigned, ok bool) {
	k := i - 1
	// (char *) malloc(n) の型の変換
	if k >= 0 && isPunct(body[k], ")") {
		depth := 0
		for ; k >= 0; k-- {
			if isPunct(body[k], ")") {
				depth++
			} else if isPunct(body[k], "(") {
				depth--
				if depth == 0 {
					k--
					break
				}
			}
		}
	}
	if k >= 1 && isPunct(body[k], "=") && !strings.ContainsAny(body[k-1].Text, "=!<>") {
		if v := lhsExpr(body, k); v != "" {
			return v, true, true
		}
	}
	if isStart(i) {
		return arg, false, true
	}
	return "", false, false
}

// normArg は引数の式を比べる形にする（空白と頭の &、包む括弧を落とす）。
func normArg(s string) string {
	s = strings.Join(strings.Fields(s), "")
	for {
		t := strings.TrimPrefix(s, "&")
		t = unwrapParens(t)
		if t == s {
			return s
		}
		s = t
	}
}

// stmtSource は from〜to 行のうち、語 word から最初の ; までを 1 行にしたもの。
func stmtSource(lines []string, from, to int, word string) string {
	if from < 1 || to > len(lines) || to < from {
		return word
	}
	s := collapseSpace(strings.Join(lines[from-1:to], " "))
	if i := wordIndex(s, word); i >= 0 {
		s = s[i:]
	}
	if j := strings.Index(s, ";"); j >= 0 {
		s = s[:j+1]
	}
	return clipText(s, 120)
}

// reErrorReturn は失敗を返すように見える return（`return -ENOMEM;`、`return NULL;`、
// `return false;`、`return ERR_PTR(err);`、`return err;`）。
var reErrorReturn = regexp.MustCompile(`^return\s*\(?\s*(?:-\s*\w|NULL\b|false\b|ERR_PTR\b|err\w*\b|error\b|rc\b|status\b)`)

// whenPrefix は確保の行の条件 a が、抜ける所の条件 b の頭と同じ並びか。条件は外から内への
// 順なので、確保の後で閉じた if の中の確保は、後の別の if に同じ文字の条件があっても合わない。
func whenPrefix(a, b []string) bool {
	if len(a) > len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// memberPath は v がメンバーの並びか配列の要素（`rel->rd_rel`、`s.buf`、`rels[i]`）か。
func memberPath(v string) bool { return strings.ContainsAny(v, ".[") || strings.Contains(v, "->") }

// pathRoot はメンバーの並びの頭の名前（`rel->rd_rel` の rel）。
func pathRoot(v string) string {
	if i := strings.IndexAny(v, ".[-"); i > 0 {
		return v[:i]
	}
	return v
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func inRanges(rs [][2]int, line int) bool {
	for _, r := range rs {
		if r[0] <= line && line <= r[1] {
			return true
		}
	}
	return false
}

// failCheck は抜ける所の条件のうち、確保の後に入った if が、確保したものを調べている
// （`if (!p) return -ENOMEM;`、`if (IS_ERR(bh)) goto out;`）か。そこは確保に失敗した道。
func failCheck(a Acquire, when []string) bool {
	if a.Var == "" {
		return false
	}
	for _, w := range when {
		if containsStr(a.When, w) || !strings.HasPrefix(w, "if ") {
			continue
		}
		if testsFailure(strings.TrimPrefix(w, "if "), a.Var) {
			return true
		}
	}
	return false
}

// testsFailure は条件 cond が、確保したもの v の失敗を調べているか（`!v`、`v == NULL`、
// `IS_ERR(v)`、`v < 0`）。`fread(v, ...) != n` のように v を使うだけの条件は失敗の道ではない。
func testsFailure(cond, v string) bool {
	q := regexp.QuoteMeta(v)
	re := regexp.MustCompile(`(?:^|[^\w>.])!\s*\(*\s*` + q + `\s*\)*\s*(?:$|[^\w.\[-])|` +
		`(?:^|[^\w>.])` + q + `\s*(?:==\s*(?:NULL|0|nullptr)\b|<\s*0|==\s*-1)|` +
		`\b(?:NULL|0)\s*==\s*` + q + `(?:$|[^\w.\[-])|` +
		`\b(?:IS_ERR|IS_ERR_OR_NULL|PTR_ERR_OR_ZERO|unlikely)\s*\(\s*!?\s*` + q + `\s*\)`)
	return re.MatchString(cond)
}

// onPath は解放の行が、抜ける所までの道の上にあるか。解放の行の条件のうち、抜ける所に
// 無いものは、確保したものを調べる条件（`if (p) free(p);`）だけを許す。
func onPath(relWhen, exitWhen []string, v string) bool {
	for _, w := range relWhen {
		if containsStr(exitWhen, w) {
			continue
		}
		if v == "" || !mentions(w, v) {
			return false
		}
	}
	return true
}

// mentions は条件の文字列が v（old.bh、&m の m）を名前として含むか。
func mentions(cond, v string) bool {
	return v != "" && wordIndex(cond, v) >= 0
}

// reDisposer は名前から後始末と分かる関数（free、_put、_release、_destroy、close、unref で終わる）。
var reDisposer = regexp.MustCompile(`(?i)(?:free|put|release|destroy|close|unref)$`)

// commentAbove は line 行のすぐ上（空行は飛ばす）のコメントを 1 行にして返す。無ければ空。
func commentAbove(lines []string, line int) string {
	i := line - 2
	for i >= 0 && strings.TrimSpace(lines[i]) == "" {
		i--
	}
	if i < 0 {
		return ""
	}
	var parts []string
	t := strings.TrimSpace(lines[i])
	switch {
	case strings.HasSuffix(t, "*/"):
		for ; i >= 0 && line-2-i < 20; i-- {
			parts = append([]string{lines[i]}, parts...)
			if strings.Contains(lines[i], "/*") {
				break
			}
		}
		if i < 0 || !strings.Contains(lines[i], "/*") {
			return ""
		}
	case strings.HasPrefix(t, "//"):
		for ; i >= 0 && strings.HasPrefix(strings.TrimSpace(lines[i]), "//"); i-- {
			parts = append([]string{lines[i]}, parts...)
		}
	default:
		return ""
	}
	var words []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		p = strings.TrimPrefix(p, "//")
		p = strings.TrimPrefix(p, "/*")
		p = strings.TrimSuffix(p, "*/")
		p = strings.TrimLeft(strings.TrimSpace(p), "*")
		words = append(words, strings.Fields(p)...)
	}
	return clipText(strings.Join(words, " "), 200)
}
