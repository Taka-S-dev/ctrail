package engine

import (
	"context"
	"errors"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// stack.go は貼り付けられたバックトレースのフレームを定義に当て、隣り合う 2 つのフレームの
// 間に呼び出しが見えるかを確かめる（stack コマンド）。読み方は stackparse.go。
//
// 確かめ方は callees と targets のまま: 呼び出し元のフレームの関数の呼び出し先に、内側の
// フレームの関数があるか（直接、ラッパーのマクロを通して、ローカルの関数ポインタを通して）、
// 関数ポインタを通す呼び出しの行き先にあるか、1 つ間の関数を挟んで届くか（インライン化で
// 消えたフレーム）。どれでもなければ「見えない」と言い、「呼んでいない」とは言わない。

// StackOptions は stack の問い。
type StackOptions struct {
	Text string
	// OuterFirst は、一覧が呼び出し元から先に並んでいること（main, foo, bar）。
	// 名前だけの一覧で指定しなければ、つながる向きを両方で数えて選ぶ
	OuterFirst bool
	// Order が "" なら形から決める（バックトレースは内側から）。"inner" / "outer" で指定
	Order string
}

// StackFrame はフレーム 1 つと、その関数の定義。
type StackFrame struct {
	N          int    `json:"n"` // 内側から 0 始まり
	Raw        string `json:"raw,omitempty"`
	Func       string `json:"func"`
	Clone      string `json:"clone,omitempty"`
	Offset     string `json:"offset,omitempty"`
	Module     string `json:"module,omitempty"`
	FramePath  string `json:"frame_file,omitempty"` // 書かれていたパス（ツリーのものとは限らない）
	Line       int    `json:"line,omitempty"`
	Unreliable bool   `json:"unreliable,omitempty"`
	// Def は選んだ定義。Static はその定義が static であること
	Def    *Loc `json:"def,omitempty"`
	Static bool `json:"static,omitempty"`
	// Defs は関数の定義の候補の数。Pick はどう選んだか: only（1 つだけ）、file（フレームの
	// ファイルで）、caller（呼び出し元が呼んでいる定義で）、callee（内側を呼んでいる候補で）、
	// ambiguous（決まらない）、none（ツリーに定義が無い）
	Defs int    `json:"defs"`
	Pick string `json:"pick"`
	// Candidates は決まらないときの候補（最初の数件）
	Candidates []Loc `json:"candidates,omitempty"`
	// TreeFile はフレームのファイルをツリーのファイルに当てたもの。LineFunc はその行を
	// 囲む関数、LineCheck は行の確かめの答え（ok / other / outside / nofile）
	TreeFile  string `json:"tree_file,omitempty"`
	LineFunc  string `json:"line_func,omitempty"`
	LineCheck string `json:"line_check,omitempty"`
	Note      string `json:"note,omitempty"`
}

// StackLink は隣り合う 2 つのフレーム（Caller が Callee を呼んだはず）の確かめ。
type StackLink struct {
	Caller int `json:"caller"`
	Callee int `json:"callee"`
	// How: direct（直接の呼び出し）、macro（ラッパーのマクロを通して）、local（関数の中の
	// 関数ポインタを通して）、pointer（関数ポインタのメンバーかフックの変数を通して）、
	// bridge（間の関数 Via を通して: インライン化されたフレームかもしれない）、
	// unseen（見えない）、unknown（呼び出し元の定義が無く確かめられない）
	How  string `json:"how"`
	Via  string `json:"via,omitempty"`
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
	Text string `json:"text,omitempty"`
	// Untyped は、関数ポインタの行き先を型を確かめずに名前で数えたものに入っていたこと
	Untyped bool   `json:"untyped,omitempty"`
	Note    string `json:"note,omitempty"`
}

// StackResult は stack の答え。
type StackResult struct {
	Format string       `json:"format"`
	Order  string       `json:"order"` // innermost-first / outermost-first（並べ直した後は常に内側から）
	Frames []StackFrame `json:"frames"`
	Links  []StackLink  `json:"links"`
	// Connected はつながりが見えた段の数、Checked は確かめた段の数
	Connected int  `json:"connected"`
	Checked   int  `json:"checked"`
	Truncated bool `json:"truncated,omitempty"`
	// Next は読み始めるとよいフレーム（内側から、ツリーに定義のある最初のフレーム。ただし
	// エラーを報告するマクロ（ereport、WARN_ON）を通して入った報告の関数は飛ばし、その
	// マクロを使ったフレームにする）。無ければ -1。NextSkipped は飛ばした報告の関数
	Next        int    `json:"next"`
	NextSkipped string `json:"next_skipped,omitempty"`
	Hint        string `json:"hint,omitempty"`
}

const (
	stackMaxFrames    = 64
	stackMaxCands     = 4                // 決まらない呼び出し元で試す候補の数
	stackBridgeFanout = 40               // 間の関数を探すときに開く呼び出し先の数
	stackBudget       = 20 * time.Second // 全体の時間の上限（間の関数の探索を打ち切る）
)

// Stack はバックトレースを読み、フレームを定義に当て、隣り合うフレームの間の呼び出しを
// 確かめる。
func (e *Engine) Stack(ctx context.Context, o StackOptions) (StackResult, error) {
	ctx = withVisScope(ctx)
	raws, format := parseStack(o.Text)
	res := StackResult{Format: format, Order: "innermost-first", Frames: []StackFrame{}, Links: []StackLink{}}
	if len(raws) == 0 {
		return res, errors.New("no stack frames found in the text: paste a gdb bt, a sanitizer or Valgrind report, a kernel oops, a WinDbg or Visual Studio call stack, addr2line -f output, or function names")
	}
	if len(raws) > stackMaxFrames {
		raws = raws[:stackMaxFrames]
		res.Truncated = true
	}
	outer := false
	switch o.Order {
	case "outer":
		outer = true
	case "inner":
	default:
		outer = o.OuterFirst
	}
	if outer {
		reverseFrames(raws)
	}
	deadline := time.Now().Add(stackBudget)
	sc := &stackCtx{e: e, callees: map[string]*CalleesResult{}, raw: map[string][]search.CalleeHit{}, stores: map[string][]funcStore{}, deadline: deadline}
	frames := e.stackFrames(ctx, raws)
	links := sc.link(ctx, frames)
	// 名前だけの一覧は向きが分からない。指定が無く、逆に並べた方がつながるなら逆にする
	if format == "names" && o.Order == "" && !o.OuterFirst && len(frames) > 1 {
		rraws := append([]rawFrame(nil), raws...)
		reverseFrames(rraws)
		rev := e.stackFrames(ctx, rraws)
		rlinks := sc.link(ctx, rev)
		if connected(rlinks) > connected(links) {
			frames, links, outer = rev, rlinks, true
			res.Hint = joinNote(res.Hint, "the names were read as callers first (more calls connect that way); pass --order inner to read them innermost first")
		} else {
			res.Hint = joinNote(res.Hint, "the names were read innermost first (the crashing function first); pass --order outer if they are listed callers first")
		}
	}
	if outer {
		res.Order = "outermost-first"
	}
	res.Frames, res.Links = frames, links
	for _, l := range links {
		if l.How == "unknown" {
			continue
		}
		res.Checked++
		if l.How != "unseen" {
			res.Connected++
		}
	}
	res.Next, res.NextSkipped = stackNext(frames, links)
	if time.Now().After(deadline) {
		res.Truncated = true
		res.Hint = joinNote(res.Hint, "the time budget ran out; links checked last may say unseen where a longer search would connect them")
	}
	return res, nil
}

// reReportName はエラーを報告する・止める関数やマクロの名前に出てくる語。
var reReportName = regexp.MustCompile(`(?i)err|abort|panic|assert|fail|bug|warn|die|fatal|report|except|throw|oops`)

// stackNext は読み始めるとよいフレームを選ぶ。内側から、ツリーに定義のある最初のフレーム。
// それがエラーを報告するマクロを通して呼ばれた報告の関数（`ereport(ERROR, ...)` の
// errfinish）なら、報告そのものは見ても仕方がないので、マクロを使った外側のフレームにする。
func stackNext(frames []StackFrame, links []StackLink) (int, string) {
	linkTo := map[int]StackLink{}
	for _, l := range links {
		linkTo[l.Callee] = l
	}
	var skipped []string
	for i := 0; i < len(frames); i++ {
		f := frames[i]
		if f.Def == nil || f.Unreliable {
			continue
		}
		if l, ok := linkTo[f.N]; ok && l.How == "macro" && (reReportName.MatchString(f.Func) || reReportName.MatchString(l.Via)) && frames[l.Caller].Def != nil {
			skipped = append(skipped, f.Func+" (through "+l.Via+")")
			continue
		}
		return i, strings.Join(skipped, ", ")
	}
	for i, f := range frames {
		if f.Def != nil && !f.Unreliable {
			return i, ""
		}
	}
	return -1, ""
}

func reverseFrames(fs []rawFrame) {
	for i, j := 0, len(fs)-1; i < j; i, j = i+1, j-1 {
		fs[i], fs[j] = fs[j], fs[i]
	}
}

func connected(ls []StackLink) int {
	n := 0
	for _, l := range ls {
		if l.How != "unseen" && l.How != "unknown" {
			n++
		}
	}
	return n
}

// stackFrames はフレームを並べて定義に当てる（名前ごとの索引の引きを並べて行う）。
func (e *Engine) stackFrames(ctx context.Context, raws []rawFrame) []StackFrame {
	frames := make([]StackFrame, len(raws))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, r := range raws {
		wg.Add(1)
		go func(i int, r rawFrame) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			frames[i] = e.stackFrame(ctx, i, r)
		}(i, r)
	}
	wg.Wait()
	return frames
}

// stackFrame はフレームの関数を定義に当て、フレームの行を確かめる。
func (e *Engine) stackFrame(ctx context.Context, n int, r rawFrame) StackFrame {
	f := StackFrame{N: n, Raw: r.Raw, Func: r.Func, Clone: r.Clone, Offset: r.Offset, Module: r.Module, FramePath: r.File, Line: r.Line, Unreliable: r.Unreliable, Pick: "none"}
	// フレームのファイルをツリーに当てる（ビルドした場所のパスのことが多いので末尾で合わせる）
	treeAbs := ""
	if r.File != "" {
		if rel, abs, ok := e.locateStackPath(r.File); ok {
			f.TreeFile, treeAbs = rel, abs
		}
	}
	if f.Func == "" {
		// 名前の無いフレーム（`??`、addr2line の場所だけの行）は、場所を囲む関数を名前にする
		if treeAbs != "" && f.Line > 0 {
			if fr, ok := funcRangeAt(treeAbs, f.Line); ok {
				f.Func, f.LineFunc, f.LineCheck = fr.Name, fr.Name, "ok"
				f.Def, f.Defs, f.Pick = &Loc{File: f.TreeFile, Line: fr.Start}, 1, "file"
				f.Static = isStaticDef(treeAbs, fr.Start)
				return f
			}
		}
		f.Note = "no function name in the frame"
		return f
	}
	d, err := e.Definition(ctx, f.Func, "", "")
	var funcs []Def
	if err == nil {
		for _, h := range d.Hits {
			if h.Kind == "func" {
				funcs = append(funcs, h)
			}
		}
	}
	f.Defs = len(funcs)
	switch {
	case len(funcs) == 0:
		f.Note = "no function definition in the tree"
		if err == nil && len(d.Hits) > 0 {
			f.Note = "no function definition in the tree (" + d.Hits[0].Kind + " at " + d.Hits[0].File + ":" + strconv.Itoa(d.Hits[0].Line) + ")"
		}
	case len(funcs) == 1:
		f.setDef(e, funcs[0], "only")
	default:
		if treeAbs != "" {
			for _, h := range funcs {
				if search.SamePath(e.Abs(h.File), treeAbs) {
					f.setDef(e, h, "file")
				}
			}
		}
		if f.Def == nil && r.File != "" {
			// ツリーに当たらないパスでも、末尾が一番長く合う定義を選ぶ
			if h, ok := longestSuffixDef(funcs, r.File); ok {
				f.setDef(e, h, "file")
			}
		}
		if f.Def == nil {
			f.Pick = "ambiguous"
			for i, h := range funcs {
				if i == stackMaxCands {
					break
				}
				f.Candidates = append(f.Candidates, Loc{File: h.File, Line: h.Line})
			}
		}
	}
	if f.Def != nil && treeAbs == "" && r.File != "" {
		// ファイル名だけ（heapam.c）や、ツリーの外の場所でビルドしたパスは、定義のファイルと
		// 名前が合えばそのファイルとみなす
		if base := path.Base(strings.ReplaceAll(r.File, "\\", "/")); sameFile(f.Def.File, base) {
			f.TreeFile, treeAbs = f.Def.File, e.Abs(f.Def.File)
		} else {
			f.LineCheck = "nofile"
		}
	}
	e.checkFrameLine(&f, treeAbs)
	return f
}

func (f *StackFrame) setDef(e *Engine, h Def, pick string) {
	f.Def = &Loc{File: h.File, Line: h.Line}
	f.Pick = pick
	f.Static = isStaticDef(e.Abs(h.File), h.Line)
}

// checkFrameLine はフレームの行がその関数の中にあるかを確かめる（ソースがビルドしたものと
// 違う、インライン化された関数の行、索引が古い、を見分ける手がかり）。
func (e *Engine) checkFrameLine(f *StackFrame, treeAbs string) {
	if f.Line <= 0 {
		return
	}
	abs := treeAbs
	if abs == "" && f.FramePath == "" && f.Def != nil {
		// 行だけがある（Visual Studio の `Line 123`）。選んだ定義のファイルの行とみなす
		abs = e.Abs(f.Def.File)
	}
	if abs == "" {
		return
	}
	fr, ok := funcRangeAt(abs, f.Line)
	switch {
	case !ok:
		f.LineCheck = "outside"
	case fr.Name == f.Func:
		f.LineCheck, f.LineFunc = "ok", fr.Name
		if f.Def == nil || f.Pick == "ambiguous" {
			f.Def, f.Pick, f.Candidates = &Loc{File: e.Rel(abs), Line: fr.Start}, "file", nil
			f.Static = isStaticDef(abs, fr.Start)
		}
	default:
		f.LineCheck, f.LineFunc = "other", fr.Name
	}
}

// longestSuffixDef は書かれたパスと末尾が一番長く合う定義（少なくともファイル名が合うもの）。
func longestSuffixDef(defs []Def, file string) (Def, bool) {
	parts := strings.Split(strings.Trim(file, "/"), "/")
	for i := 0; i < len(parts); i++ {
		suffix := strings.Join(parts[i:], "/")
		var hit []Def
		for _, h := range defs {
			if sameFile(h.File, suffix) {
				hit = append(hit, h)
			}
		}
		if len(hit) == 1 {
			return hit[0], true
		}
		if len(hit) > 1 {
			return Def{}, false
		}
	}
	return Def{}, false
}

// locateStackPath はフレームのパス（ビルドした場所の絶対パス、Windows のパス）をツリーの
// ファイルに当てる。ドライブ文字と先頭の / を落としてから、差分のパスと同じく末尾で合わせる。
func (e *Engine) locateStackPath(p string) (rel, abs string, ok bool) {
	p = strings.ReplaceAll(p, "\\", "/")
	if len(p) >= 2 && p[1] == ':' {
		p = p[2:]
	}
	p = strings.TrimLeft(p, "/")
	for strings.HasPrefix(p, "../") || strings.HasPrefix(p, "./") {
		p = p[strings.Index(p, "/")+1:]
	}
	if p == "" {
		return "", "", false
	}
	return e.locateDiffPath(p)
}

// stackCtx は 1 回の stack の問い合わせの控え（段ごとの確かめを並べて行うので、控えは
// mu の下で読み書きする）。
type stackCtx struct {
	e        *Engine
	callees  map[string]*CalleesResult // 定義の位置 → callees の答え
	raw      map[string][]search.CalleeHit
	stores   map[string][]funcStore // 関数の名前 → それを入れているメンバー
	mu       sync.Mutex
	deadline time.Time
}

func (s *stackCtx) calleesOf(ctx context.Context, l Loc) *CalleesResult {
	k := l.File + ":" + strconv.Itoa(l.Line)
	s.mu.Lock()
	r, ok := s.callees[k]
	s.mu.Unlock()
	if ok {
		return r
	}
	var out *CalleesResult
	if r, err := s.e.Callees(ctx, CalleesOptions{File: l.File, Line: l.Line}); err == nil {
		out = &r
	}
	s.mu.Lock()
	s.callees[k] = out
	s.mu.Unlock()
	return out
}

// stackLinkWorkers は段の確かめを並べて行う数。1 段の確かめは呼び出し先ごとに索引を
// 引く（プロセスを起こす）ので、段を順に確かめると 15 段で 10 秒を超える。
const stackLinkWorkers = 6

// link は内側から並べたフレームの、隣り合う組を確かめる。`? ` の付いた信用できない
// フレームは飛ばし、その前後をつなぐ。定義の決まっている組は並べて確かめ、決まらない
// フレーム（確かめの中で定義を選び直す）を含む組は、その後で順に確かめる。
func (s *stackCtx) link(ctx context.Context, frames []StackFrame) []StackLink {
	var idx []int
	for i, f := range frames {
		if !f.Unreliable {
			idx = append(idx, i)
		}
	}
	n := len(idx) - 1
	if n < 0 {
		n = 0
	}
	links := make([]StackLink, n)
	var later []int
	var wg sync.WaitGroup
	sem := make(chan struct{}, stackLinkWorkers)
	for k := 0; k < n; k++ {
		callee, caller := &frames[idx[k]], &frames[idx[k+1]]
		if callee.Pick == "ambiguous" || caller.Pick == "ambiguous" {
			later = append(later, k)
			continue
		}
		wg.Add(1)
		go func(k int, caller, callee *StackFrame) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			links[k] = s.check(ctx, caller, callee)
		}(k, caller, callee)
	}
	wg.Wait()
	for _, k := range later {
		links[k] = s.check(ctx, &frames[idx[k+1]], &frames[idx[k]])
	}
	return links
}

// check は caller が callee を呼んでいるかを確かめる。決まらない定義は、呼び出しが
// 見えた候補で決める。
func (s *stackCtx) check(ctx context.Context, caller, callee *StackFrame) StackLink {
	l := StackLink{Caller: caller.N, Callee: callee.N, How: "unknown"}
	if callee.Func == "" {
		l.Note = "the inner frame has no function name"
		return l
	}
	var cands []Loc
	switch {
	case caller.Def != nil:
		cands = []Loc{*caller.Def}
	case caller.Pick == "ambiguous":
		cands = caller.Candidates
	default:
		if caller.Func == "" {
			l.Note = "the outer frame has no function name"
		} else {
			l.Note = caller.Func + " has no definition in the tree"
		}
		return l
	}
	var first, best StackLink
	var bestLoc Loc
	found := 0
	for i, c := range cands {
		got := s.checkFrom(ctx, c, caller, callee)
		if i == 0 {
			first = got
		}
		if got.How == "unseen" || got.How == "unknown" {
			continue
		}
		found++
		if found == 1 || stackRank(got.How) < stackRank(best.How) {
			best, bestLoc = got, c
		}
	}
	if found == 0 {
		best = first
		if len(cands) > 1 {
			best.Note = joinNote("none of the "+strconv.Itoa(len(cands))+" definitions of "+caller.Func+" tried calls "+callee.Func, best.Note)
		}
	}
	best.Caller, best.Callee = caller.N, callee.N
	if caller.Pick == "ambiguous" && found == 1 {
		caller.Def, caller.Pick, caller.Candidates = &bestLoc, "callee", nil
		caller.Static = isStaticDef(s.e.Abs(bestLoc.File), bestLoc.Line)
	}
	return best
}

func stackRank(how string) int {
	switch how {
	case "direct":
		return 0
	case "macro":
		return 1
	case "local":
		return 2
	case "pointer":
		return 3
	case "passed":
		return 4
	case "bridge":
		return 5
	}
	return 9
}

var reStackWord = regexp.MustCompile(`[A-Za-z_]\w*`)

// checkFrom は定義 at の関数が callee を呼んでいるかを確かめる。まず本体の呼び出しの名前
// だけを見て（速い）、無ければ callees の答え（マクロ、ローカルの関数ポインタ、関数ポインタの
// 行き先）で、それでも無ければ間の関数を 1 つ挟んで探す。
func (s *stackCtx) checkFrom(ctx context.Context, at Loc, caller, callee *StackFrame) StackLink {
	l := StackLink{How: "unseen", File: at.File}
	name := callee.Func
	if i := strings.LastIndex(name, "::"); i >= 0 {
		name = name[i+2:]
	}
	abs := s.e.Abs(at.File)
	// フレームの行（呼び出しから戻る所）に近い呼び出しを選ぶ
	frameLine := 0
	if caller.Line > 0 && (caller.TreeFile == "" || search.SamePath(caller.TreeFile, at.File)) && caller.LineCheck != "other" {
		frameLine = caller.Line
	}
	raw := s.rawCallees(ctx, at)
	if callee.Def == nil {
		// C ライブラリの中の別名（__GI_abort は abort として呼ばれる）
		name = libcAlias(name, raw)
	}
	var direct *search.CalleeHit
	for i := range raw {
		h := &raw[i]
		if h.Indirect || h.Name != name {
			continue
		}
		if direct == nil || closer(h.CallLine, direct.CallLine, frameLine) {
			direct = h
		}
	}
	if direct != nil {
		l.How, l.Line, l.Text = "direct", direct.CallLine, strings.TrimSpace(direct.Text)
		if frameLine > 0 && frameLine != direct.CallLine {
			if ln := lineCalling(abs, frameLine, name); ln > 0 {
				l.Line, l.Text = ln, lineText(abs, ln)
			}
		}
		// 呼び出し元から見える定義（static はそのファイルのもの）で、内側のフレームの定義を
		// 決める・確かめる
		if callee.Pick != "only" && callee.Pick != "none" {
			c := s.e.enrichCallee(ctx, name, abs, at.File)
			s.pickByCaller(callee, &c, &l)
		}
		return l
	}
	// 名前で渡している（`INDIRECT_CALL_2(p->handler, NAME, ...)`、`NF_HOOK(..., NAME)`）
	if p, ok := s.passedLink(ctx, at, name, frameLine); ok {
		if callee.Pick != "only" && callee.Pick != "none" {
			c := s.e.enrichCallee(ctx, name, abs, at.File)
			s.pickByCaller(callee, &c, &p)
		}
		return p
	}
	// メンバーを通す呼び出しの行き先（callees の答えを待たずに）
	if p, ok := s.memberLink(ctx, at, raw, name, frameLine); ok {
		return p
	}
	// 引数で受けた関数をメンバーへ入れる登録（`open_softirq(NR, f)`）を通して、呼び出し元の
	// `->m(` に届くか
	if r, ok := s.registeredLink(ctx, at, raw, name); ok {
		return r
	}
	cr := s.calleesOf(ctx, at)
	if cr == nil {
		l.How = "unknown"
		l.Note = "could not read the calls of " + caller.Func
		return l
	}
	var hit *Callee
	for i := range cr.Callees {
		c := &cr.Callees[i]
		if c.Name != name {
			continue
		}
		if hit == nil || closer(c.CallLine, hit.CallLine, frameLine) {
			hit = c
		}
	}
	if hit != nil {
		l.How, l.Line, l.Text = calleeHow(hit), hit.CallLine, hit.Text
		switch l.How {
		case "macro":
			l.Via = hit.ViaMacro
			if ln := callStartBefore(abs, at.Line, hit.ViaMacro, frameLine); ln > 0 {
				l.Line, l.Text = ln, lineText(abs, ln)
			}
		case "local":
			l.Via = hit.Via
		}
		s.pickByCaller(callee, hit, &l)
		return l
	}
	// ラッパーのマクロのうち、callees が選んだのとは別の #define（#if で分かれたもの）が呼ぶ
	if m, ok := s.macroWithOtherDef(ctx, cr, raw, name, frameLine); ok {
		return m
	}
	// 関数ポインタを通す呼び出しの行き先
	var onLine *IndirectCall
	for i := range cr.Indirect {
		ic := cr.Indirect[i]
		if frameLine > 0 && ic.CallLine == frameLine {
			onLine = &cr.Indirect[i]
		}
		if s.pointerReaches(ctx, at.File, &ic, name, &l) {
			l.How, l.Line, l.Text, l.Via = "pointer", ic.CallLine, ic.Text, ptrLabel(ic)
			return l
		}
	}
	// 間の関数を 1〜2 つ挟んで届くか（インライン化で消えたフレーム）
	if b, ok := s.bridge(ctx, at, cr, name, frameLine); ok {
		return b
	}
	// 実行時の登録（INIT_WORK(&w, fn)、kthread_run(fn, ...)）で関数ポインタに入り、
	// 呼び出し元がポインタを通して呼ぶ。入れたメンバーと呼ぶポインタは突き合わせられない
	if r, ok := s.runtimeRegisteredLink(ctx, at, cr, name, frameLine); ok {
		return r
	}
	switch {
	case onLine != nil:
		l.Line, l.Text, l.Via = onLine.CallLine, onLine.Text, ptrLabel(*onLine)
		l.Note = "the frame's line calls through " + ptrLabel(*onLine) + ", but " + callee.Func + " is not among the functions seen stored in it"
	case len(cr.Indirect) > 0:
		var ms []string
		for i, ic := range cr.Indirect {
			if i == 3 {
				ms = append(ms, "...")
				break
			}
			ms = append(ms, ptrLabel(ic)+"@"+strconv.Itoa(ic.CallLine))
		}
		l.Note = "no call seen; maybe inlined, a tail call, or a pointer stored where the text does not show (" + caller.Func + " calls through " + strings.Join(ms, ", ") + ")"
	default:
		l.Note = "no call seen; maybe an inlined function, a tail call, or a callback registered at run time"
	}
	return l
}

// macroWithOtherDef は、呼び出し元が使うマクロ（callees が落としたもの）の #define の
// どれかが name を呼んでいるかを見る。#if で分かれたマクロ（Assert が何もしない形と
// 失敗を報告する形を持つ）では、callees は 1 つの #define しか見ない。
func (s *stackCtx) macroWithOtherDef(ctx context.Context, cr *CalleesResult, raw []search.CalleeHit, name string, frameLine int) (StackLink, bool) {
	seen := map[string]bool{}
	for _, m := range cr.Excluded.Macros {
		if seen[m] || len(seen) >= 40 {
			continue
		}
		seen[m] = true
		d, err := s.e.Definition(ctx, m, "", "")
		if err != nil {
			continue
		}
		var defs []Def
		for _, h := range d.Hits {
			if h.Kind == "define" {
				defs = append(defs, h)
			}
		}
		for _, h := range defs {
			if !hasString(s.e.macroCallees(ctx, m, Loc{File: h.File, Line: h.Line}), name) {
				continue
			}
			l := StackLink{How: "macro", Via: m, File: cr.File}
			for _, x := range raw {
				if x.Name == m {
					l.Line, l.Text = x.CallLine, strings.TrimSpace(x.Text)
					break
				}
			}
			// 本体の呼び出しの名前は 1 つにまとめてあるので、フレームの行の呼び出し（その行か、
			// その前で一番近い呼び出し）を本体から探し直す
			if ln := callStartBefore(s.e.Abs(cr.File), cr.Line, m, frameLine); ln > 0 {
				l.Line, l.Text = ln, lineText(s.e.Abs(cr.File), ln)
			}
			if len(defs) > 1 {
				l.Note = "the #define at " + h.File + ":" + strconv.Itoa(h.Line) + " calls it (" + strconv.Itoa(len(defs)) + " #defines of " + m + "; which one is built depends on #if)"
			}
			return l, true
		}
	}
	return StackLink{}, false
}

// pickByCaller は、呼び出し元が呼んでいる定義 c で内側のフレームの定義を決める（決まって
// いなければ）か、フレームの定義と違えばそう書き添える。
func (s *stackCtx) pickByCaller(callee *StackFrame, c *Callee, l *StackLink) {
	if c.Def == nil || c.Kind != "func" || c.NotVisible {
		return
	}
	switch {
	case callee.Pick == "ambiguous":
		callee.Def, callee.Pick, callee.Candidates = c.Def, "caller", nil
		callee.Static = isStaticDef(s.e.Abs(c.Def.File), c.Def.Line)
	case callee.Def != nil && !search.SamePath(c.Def.File, callee.Def.File):
		l.Note = joinNote(l.Note, "the call picks the definition at "+c.Def.File+":"+strconv.Itoa(c.Def.Line)+", not the frame's "+callee.Def.File)
	}
}

// rawCallees は定義 at の関数の本体にある呼び出しの名前（定義は引かない）。
func (s *stackCtx) rawCallees(ctx context.Context, at Loc) []search.CalleeHit {
	k := at.File + ":" + strconv.Itoa(at.Line)
	s.mu.Lock()
	r, ok := s.raw[k]
	s.mu.Unlock()
	if ok {
		return r
	}
	r, _, _, _ = search.FindCallees(ctx, s.e.Abs(at.File), at.Line, s.e.Root)
	s.mu.Lock()
	s.raw[k] = r
	s.mu.Unlock()
	return r
}

func closer(a, b, target int) bool {
	if target <= 0 {
		return false
	}
	return absInt(a-target) < absInt(b-target)
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func calleeHow(c *Callee) string {
	switch {
	case c.ViaMacro != "":
		return "macro"
	case c.Via != "":
		return "local"
	}
	return "direct"
}

func ptrLabel(ic IndirectCall) string {
	if ic.Pointer {
		return ic.Name
	}
	return "->" + ic.Name
}

// pointerReaches は関数ポインタを通す呼び出し ic の行き先に name があるか。
func (s *stackCtx) pointerReaches(ctx context.Context, file string, ic *IndirectCall, name string, l *StackLink) bool {
	for _, t := range ic.Targets {
		if t == name {
			return true
		}
	}
	if ic.Resolved && ic.Total <= len(ic.Targets) && ic.Untyped == 0 {
		return false
	}
	if ic.Pointer {
		names, err := s.e.indirectTargetNames(ctx, file, ic)
		if err != nil {
			return false
		}
		for _, t := range names {
			if t == name {
				return true
			}
		}
		return false
	}
	t, err := s.e.Targets(ctx, TargetsOptions{File: file, Line: ic.CallLine, Member: ic.Name, noDefs: true})
	if err != nil {
		return false
	}
	for _, x := range t.Targets {
		if x.Func == name {
			return true
		}
	}
	for _, x := range t.Untyped {
		if x.Func == name {
			l.Untyped = true
			return true
		}
	}
	return false
}

// callStartBefore は定義 defLine の関数の本体で、frameLine 行か、その前で一番近い
// `name(` の行を返す（複数行にわたる呼び出しでは、フレームの行は呼び出しの途中になる）。
// frameLine が 0 か、見つからなければ 0。
func callStartBefore(abs string, defLine int, name string, frameLine int) int {
	if frameLine <= 0 {
		return 0
	}
	sc := scopeAt(abs, defLine)
	if sc.start == 0 || frameLine < sc.start || frameLine > sc.end {
		return 0
	}
	code := search.CodeLines(sc.lines)
	re := regexp.MustCompile(`(?:^|[^\w.>])` + regexp.QuoteMeta(name) + `\s*\(`)
	for i := frameLine; i >= sc.start && i > frameLine-40; i-- {
		if i <= len(code) && re.MatchString(code[i-1]) {
			return i
		}
	}
	return 0
}

// lineCalling は file の line 行に name の語があればその行を、無ければ 1 行前（戻り先の
// 行は呼び出しの次の行のことがある）にあればその行を返す。どちらにも無ければ 0。
func lineCalling(abs string, line int, name string) int {
	lines, err := search.CachedLines(abs)
	if err != nil {
		return 0
	}
	for _, ln := range []int{line, line - 1} {
		if ln < 1 || ln > len(lines) {
			continue
		}
		for _, w := range reStackWord.FindAllString(lines[ln-1], -1) {
			if w == name {
				return ln
			}
		}
	}
	return 0
}

func lineText(abs string, line int) string {
	lines, err := search.CachedLines(abs)
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[line-1])
}

// joinNote は 2 つの説明を ; でつなぐ（片方が空ならもう片方）。
func joinNote(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}

// libcAlias は C ライブラリの中の名前（__GI_abort、__libc_malloc）を、本体の呼び出しに
// 書かれている名前（abort、malloc）に直す。呼び出しに無ければ name のまま。
func libcAlias(name string, raw []search.CalleeHit) string {
	alt := name
	for _, p := range []string{"__GI_", "__libc_", "__GI___libc_"} {
		alt = strings.TrimPrefix(alt, p)
	}
	if alt == name {
		return name
	}
	for _, h := range raw {
		if h.Name == alt {
			return alt
		}
	}
	return name
}
