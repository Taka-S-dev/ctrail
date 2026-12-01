package engine

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// `expand`: 式 1 つ（または FILE:LINE の文）のマクロを、プリプロセッサと同じ決まりで
// 展開して見せる。定義は索引から引く。#if は評価しないので、同じ名前の #define が
// 条件ごとに別にあるときは、どれを使ったかと、ほかの定義とその条件を並べる。

// ExpandOptions は展開の問い合わせ。
type ExpandOptions struct {
	Expr string // 展開する式。File と Line を渡したときは空でよい
	File string // FILE:LINE の文を展開するとき
	Line int
	// Use は定義が複数あるマクロに使う定義（名前 → FILE か FILE:LINE）
	Use map[string]string
	// Choose は定義が複数あるときにどれを使うかを決めるつなぎ目（ビルドの設定から選ぶ
	// 仕組みを後から足すため）。-1 を返すと既定の選び方に任せる
	Choose func(name string, alts []MacroAlt) int
	// Depth が 1 以上なら、その段数までだけ展開する（1 は式に書かれたマクロだけ）
	Depth int
	// Keep は展開しないで残すマクロの名前
	Keep []string
}

// MacroAlt は同じ名前の #define の 1 つ。
type MacroAlt struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`           // 継続行をつないだ #define
	Cond *Cond  `json:"cond,omitempty"` // 囲む #if
	Used bool   `json:"used,omitempty"` // 展開に使った
}

// ExpandChoice は定義が複数あったマクロと、どれを使ったか。
type ExpandChoice struct {
	Name   string     `json:"name"`
	Alts   []MacroAlt `json:"alternatives"`
	Reason string     `json:"reason"` // なぜそれを使ったか
}

// ExpandStep は外側で 1 つのマクロを展開した後の文。
type ExpandStep struct {
	Macro string `json:"macro"`
	File  string `json:"file,omitempty"`
	Line  int    `json:"line,omitempty"`
	// Inner はこの展開の引数の中で先に展開したマクロ
	Inner []string `json:"inner,omitempty"`
	Text  string   `json:"text"`
}

// ExpandResult は展開の答え。
type ExpandResult struct {
	Input   string         `json:"input"`
	From    *Loc           `json:"from,omitempty"` // FILE:LINE から読んだ文
	Final   string         `json:"final"`
	Steps   []ExpandStep   `json:"steps"`
	Choices []ExpandChoice `json:"choices,omitempty"`
	Macros  int            `json:"macros"` // 展開した回数（引数の中も数える）
	Notes   []string       `json:"notes,omitempty"`
	Stopped string         `json:"stopped,omitempty"` // 上限で止めた理由
	// Kept は Depth か Keep のために展開しないで残したマクロの名前
	Kept []string `json:"kept,omitempty"`
	Hint string   `json:"hint,omitempty"`
}

// expandStmtLines は FILE:LINE から読む文の行の上限。
const expandStmtLines = 30

// Expand は式か文のマクロを展開する。
func (e *Engine) Expand(ctx context.Context, o ExpandOptions) (ExpandResult, error) {
	res := ExpandResult{Steps: []ExpandStep{}}
	from := ""
	text := o.Expr
	if o.File != "" {
		abs := e.Abs(o.File)
		lines, err := search.CachedLines(abs)
		if err != nil {
			return res, err
		}
		if o.Line < 1 || o.Line > len(lines) {
			return res, errors.New(o.File + " has " + strconv.Itoa(len(lines)) + " lines")
		}
		text = statementFrom(lines, o.Line)
		from = abs
		res.From = &Loc{File: e.Rel(abs), Line: o.Line}
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return res, errors.New("pass an expression to expand, or FILE:LINE")
	}
	res.Input = squash(text)
	toks := lexPP(text)
	// 式に呼び出しの形で書かれた名前（と、名前 1 つだけの式）は、.c の中の #define でも
	// 引く。引数に書いた名前（head、list）まで .c の定義で置き換えると、別のファイルの
	// ローカルなマクロを持ち込む
	asked := map[string]bool{}
	for i, t := range toks {
		if t.kind == 'i' && (len(toks) == 1 || i+1 < len(toks) && toks[i+1].text == "(") {
			asked[t.text] = true
		}
	}
	choose := o.Choose
	if choose == nil && e.ActiveProfile(ctx) != nil {
		choose = profileChoose
	}
	lk := &macroLookup{e: e, ctx: ctx, from: from, asked: asked, use: o.Use, choose: choose, entries: map[string]*lookupEntry{}, prof: e.ActiveProfile(ctx)}
	lk.prefetch(toks)
	keep := map[string]bool{}
	for _, k := range o.Keep {
		for _, n := range strings.Split(k, ",") {
			if n = strings.TrimSpace(n); n != "" {
				keep[n] = true
			}
		}
	}
	kept := map[string]bool{}
	x := &ppExpander{
		maxDepth: o.Depth,
		lookup: func(name string) (*ppMacro, bool) {
			if keep[name] {
				if m, ok := lk.get(name); ok && m != nil {
					kept[name] = true
				}
				return nil, false
			}
			return lk.get(name)
		},
		onStep: func(name string, inner []string, out, in []ppTok) {
			st := ExpandStep{Macro: name, Inner: dedupe(inner), Text: renderPP(append(cloneToks(out), in...))}
			if d := lk.used(name); d != nil {
				st.File, st.Line = d.File, d.Line
			}
			res.Steps = append(res.Steps, st)
		},
		onNote: func(s string) {
			for _, n := range res.Notes {
				if n == s {
					return
				}
			}
			res.Notes = append(res.Notes, s)
		},
	}
	res.Final = renderPP(x.expand(toks, true))
	res.Macros = x.steps
	res.Stopped = x.stopped
	for n := range kept {
		res.Kept = append(res.Kept, n)
	}
	sort.Strings(res.Kept)
	if len(x.depthCut) > 0 {
		res.Notes = append(res.Notes, "stopped at depth "+strconv.Itoa(o.Depth)+": "+strings.Join(x.depthCut, ", ")+" left as is (raise --depth to expand them)")
	}
	if len(res.Kept) > 0 {
		res.Notes = append(res.Notes, strings.Join(res.Kept, ", ")+" kept as is (--keep)")
	}
	res.Choices = lk.choices()
	res.Notes = append(res.Notes, lk.profileNotes()...)
	switch {
	case x.steps == 0 && len(res.Kept) > 0:
	case x.steps == 0:
		res.Hint = "no macro found to expand (an identifier is expanded only if the index has a #define for it; a #define in a .c file counts only in that file)"
	case len(res.Choices) > 0:
		res.Hint = "some macros have several #defines under different #if branches; the one used is marked, pass --use NAME=FILE[:LINE] to pick another"
	}
	return res, nil
}

func dedupe(xs []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// statementFrom は line 行から始まる文を読む。; か { （括弧の外）で終わる。括弧が閉じて
// 行が ) で終わるとき（foreach(...) のように後ろに文や { が続くマクロ）もそこで終わる。
func statementFrom(lines []string, line int) string {
	var b strings.Builder
	depth := 0
	for i := line; i <= len(lines) && i < line+expandStmtLines; i++ {
		l := stripCommentsKeepQuotes(lines[i-1])
		quote := byte(0)
		for j := 0; j < len(l); j++ {
			c := l[j]
			if quote != 0 {
				if c == '\\' {
					j++
				} else if c == quote {
					quote = 0
				}
				continue
			}
			switch c {
			case '"', '\'':
				quote = c
			case '(', '[':
				depth++
			case ')', ']':
				depth--
			case ';':
				if depth <= 0 {
					b.WriteString(l[:j+1])
					return b.String()
				}
			case '{':
				if depth <= 0 {
					b.WriteString(l[:j])
					return b.String()
				}
			}
		}
		b.WriteString(l + "\n")
		t := strings.TrimSpace(l)
		if depth <= 0 && (strings.HasSuffix(t, ")") || strings.HasPrefix(t, "#")) {
			break
		}
	}
	return b.String()
}

// macroLookup は展開中に名前からマクロの定義を引く（結果は覚えておく）。
type macroLookup struct {
	e      *Engine
	ctx    context.Context
	from   string          // FILE:LINE の文のファイル（絶対パス）。式なら空
	asked  map[string]bool // 式そのものに書かれた名前
	use    map[string]string
	choose func(string, []MacroAlt) int
	// prof はビルドの設定（nil 可）。設定が値を与える名前はその値に置き換え、
	// 定義されないとする名前は置き換えない（ツリーの #define より設定が勝つ）
	prof *search.Profile

	mu      sync.Mutex
	entries map[string]*lookupEntry
}

type lookupEntry struct {
	once   sync.Once
	m      *ppMacro
	def    *MacroAlt
	choice *ExpandChoice
	// fromProfile は設定から決めた名前への言葉（値を使った、定義されないので残した）
	fromProfile string
}

// profileNotes は設定で値を決めた名前の言葉を、名前の順に返す。
func (lk *macroLookup) profileNotes() []string {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	var out []string
	for _, en := range lk.entries {
		if en.fromProfile != "" {
			out = append(out, en.fromProfile)
		}
	}
	sort.Strings(out)
	return out
}

func (lk *macroLookup) entry(name string) *lookupEntry {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	en := lk.entries[name]
	if en == nil {
		en = &lookupEntry{}
		lk.entries[name] = en
	}
	return en
}

// headerMacroWords は cKeyword にあるが、C11 / C99 では標準ヘッダの #define で作られる名前
// （<assert.h> の static_assert、<stdalign.h> の alignof、<stdbool.h> の bool true false）。
// ツリーが自分で #define していれば（Linux の build_bug.h の static_assert）、それで展開する。
var headerMacroWords = map[string]bool{"static_assert": true, "alignof": true, "bool": true, "true": true, "false": true}

func (lk *macroLookup) get(name string) (*ppMacro, bool) {
	if cKeyword[name] && !headerMacroWords[name] || name == "__VA_ARGS__" || name == "__VA_OPT__" {
		return nil, false
	}
	en := lk.entry(name)
	en.once.Do(func() { lk.resolve(name, en) })
	if en.m == nil {
		return nil, false
	}
	return en.m, true
}

// prefetch は字句の中の名前を、先にまとめて並列に引いておく（1 つずつ引くと索引を
// 名前の数だけ順に待つ）。
func (lk *macroLookup) prefetch(ts []ppTok) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	seen := map[string]bool{}
	for _, t := range ts {
		if t.kind != 'i' || seen[t.text] {
			continue
		}
		seen[t.text] = true
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			lk.get(n)
		}(t.text)
	}
	wg.Wait()
}

func (lk *macroLookup) used(name string) *MacroAlt {
	lk.mu.Lock()
	en := lk.entries[name]
	lk.mu.Unlock()
	if en == nil {
		return nil
	}
	return en.def
}

func (lk *macroLookup) choices() []ExpandChoice {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	var out []ExpandChoice
	for _, en := range lk.entries {
		if en.choice != nil && en.m != nil {
			out = append(out, *en.choice)
		}
	}
	sortChoices(out)
	return out
}

func sortChoices(cs []ExpandChoice) {
	for i := 1; i < len(cs); i++ {
		for j := i; j > 0 && cs[j].Name < cs[j-1].Name; j-- {
			cs[j], cs[j-1] = cs[j-1], cs[j]
		}
	}
}

// isSourceFile は #define がそのファイルの中でしか効かないファイル（.c など）か。
func isSourceFile(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".c", ".cc", ".cpp", ".cxx", ".c++", ".y", ".l":
		return true
	}
	return false
}

// resolve は name の #define を引き、展開に使う 1 つを決める。
func (lk *macroLookup) resolve(name string, en *lookupEntry) {
	if lk.ctx.Err() != nil {
		return
	}
	switch st, v, from := lk.prof.Lookup(name); st {
	case 1:
		text := "#define " + name + " " + v
		if m, ok := parseDefine(text); ok {
			alt := MacroAlt{Text: text}
			en.m, en.def = &m, &alt
			en.fromProfile = name + " = " + strings.TrimSpace(v) + " from the profile (" + from + ")"
			go lk.prefetch(m.Body)
		}
		return
	case -1:
		en.fromProfile = name + " left as is: the profile leaves it undefined (" + from + ")"
		return
	}
	type cand struct {
		m   ppMacro
		alt MacroAlt
		abs string
	}
	var cands []cand
	seen := map[string]bool{}
	for _, h := range lk.e.indexDefs(lk.ctx, name) {
		if h.Kind != "define" {
			continue
		}
		abs := lk.e.Abs(h.File)
		// .c の中の #define はそのファイルでしか効かない。式から引くときは、式に呼び出しの
		// 形で書かれた名前だけ（展開の途中で出てきた名前を、無関係な .c の定義で置き換えない）
		if isSourceFile(abs) && !(lk.from != "" && search.SamePath(abs, lk.from)) && !(lk.from == "" && lk.asked[name]) {
			continue
		}
		text, ok := defineText(abs, h.Line)
		if !ok {
			continue
		}
		m, ok := parseDefine(text)
		if !ok || m.Name != name {
			continue
		}
		key := strings.Join(m.Params, ",") + "|" + strconv.FormatBool(m.Func) + "|" + renderPP(m.Body)
		if seen[key] {
			continue
		}
		seen[key] = true
		cands = append(cands, cand{m: m, abs: abs, alt: MacroAlt{File: lk.e.Rel(abs), Line: h.Line, Text: squash(strings.ReplaceAll(stripCommentsKeepQuotes(text), "\\\n", " "))}})
	}
	if len(cands) == 0 {
		return
	}
	pick, reason := 0, ""
	if len(cands) > 1 {
		locs := make([]Loc, len(cands))
		alts := make([]MacroAlt, len(cands))
		for i := range cands {
			locs[i] = Loc{File: cands[i].alt.File, Line: cands[i].alt.Line}
		}
		for i, c := range lk.e.condNotes(lk.ctx, locs) {
			cands[i].alt.Cond = c
		}
		for i := range cands {
			alts[i] = cands[i].alt
		}
		pick, reason = lk.pick(name, alts, func(i int) string { return cands[i].abs })
		cands[pick].alt.Used = true
		ch := &ExpandChoice{Name: name, Reason: reason}
		for i := range cands {
			ch.Alts = append(ch.Alts, cands[i].alt)
		}
		en.choice = ch
	}
	m := cands[pick].m
	alt := cands[pick].alt
	en.m, en.def = &m, &alt
	// 本体の名前も次に引くので、先に並列で引いておく
	go lk.prefetch(m.Body)
}

// profileChoose はビルドの設定で同じ名前の #define から 1 つを選ぶ（Choose のつなぎ目）。
// 設定で #if が真と決まる定義が 1 つだけならそれ、設定で切れていない定義が 1 つだけなら
// それを使う。決まらなければ -1（既定の選び方に任せる）。定義の Cond には condNotes が
// 設定での答え（Built）を付けている。
func profileChoose(_ string, alts []MacroAlt) int {
	yes, open := -1, -1
	nYes, nOpen := 0, 0
	for i, a := range alts {
		if a.Cond == nil || a.Cond.Built != "no" {
			nOpen++
			open = i
		}
		if a.Cond != nil && a.Cond.Built == "yes" {
			nYes++
			yes = i
		}
	}
	switch {
	case nYes == 1:
		return yes
	case nOpen == 1:
		return open
	}
	return -1
}

// pick は同じ名前の定義の中から使う 1 つを選ぶ。
func (lk *macroLookup) pick(name string, alts []MacroAlt, absOf func(int) string) (int, string) {
	if u, ok := lk.use[name]; ok {
		f, line, _ := strings.Cut(u, ":")
		ln, _ := strconv.Atoi(line)
		for i, a := range alts {
			if sameFile(a.File, f) && (ln == 0 || ln == a.Line) {
				return i, "picked with --use"
			}
		}
	}
	if lk.choose != nil {
		if i := lk.choose(name, alts); i >= 0 && i < len(alts) {
			return i, "picked by the build settings"
		}
	}
	// 設定で切れている定義は、ほかの選び方でも使わない
	out := func(a MacroAlt) bool { return a.Cond != nil && a.Cond.Built == "no" }
	if lk.from != "" {
		for i, a := range alts {
			if search.SamePath(absOf(i), lk.from) && !out(a) {
				return i, "the #define in the same file"
			}
		}
	}
	if lk.e.ActiveProfile(lk.ctx) != nil {
		for i, a := range alts {
			if !out(a) {
				return i, "the first the profile does not compile out (the profile does not decide among the rest)"
			}
		}
	}
	for i, a := range alts {
		if a.Cond != nil && a.Cond.Likely == "on" {
			return i, "the first whose #if is likely on (its flags are defined nowhere in the tree)"
		}
	}
	for i, a := range alts {
		if a.Cond == nil || len(a.Cond.If) == 0 {
			return i, "the first not under #if"
		}
	}
	for i, a := range alts {
		if a.Cond == nil || a.Cond.Likely != "off" {
			return i, "the first whose #if is not likely off"
		}
	}
	return 0, "the first in the index; #if is not evaluated"
}

// defineText は file の line 行の #define を、継続行と複数行のコメントまでつないで返す。
func defineText(absFile string, line int) (string, bool) {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return "", false
	}
	var b strings.Builder
	inComment := false
	for i := line; i <= len(lines) && i < line+200; i++ {
		l := strings.TrimRight(lines[i-1], " \t\r")
		b.WriteString(l + "\n")
		inComment = openComment(l, inComment)
		if !strings.HasSuffix(l, "\\") && !inComment {
			break
		}
	}
	return b.String(), true
}

// openComment は inComment から始めて l を読んだ後、/* */ の中にいるか。
func openComment(l string, inComment bool) bool {
	quote := byte(0)
	for j := 0; j < len(l); j++ {
		c := l[j]
		switch {
		case inComment:
			if c == '*' && j+1 < len(l) && l[j+1] == '/' {
				inComment = false
				j++
			}
		case quote != 0:
			if c == '\\' {
				j++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '/' && j+1 < len(l) && l[j+1] == '/':
			return false
		case c == '/' && j+1 < len(l) && l[j+1] == '*':
			inComment = true
			j++
		}
	}
	return inComment
}
