package engine

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/model"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ## で組み立てられる関数の名前（unused が「たぶん使われている」にするため）。
//
// 関数の名前が文字に出てこなくても、マクロが ## でつないで作った名前で使われていることがある:
//
//	#define STEMMER_MODULE(name,enc,senc) {..., name##_##senc##_create_env, ...}
//	STEMMER_MODULE(irish, PG_LATIN1, ISO_8859_1)     → irish_ISO_8859_1_create_env
//
// マクロの中から別のマクロへ引数を渡して ## させる形も追う（CONFIGFS_ATTR が
// CONFIGFS_ATTR_PERM に渡し、そこで `_pfx##_name##_show` になる。simplehash.h の
// SH_ALLOCATE → SH_MAKE_NAME → SH_MAKE_NAME_ → CppConcat の 3 段）。
//
// やり方: ツリーの ## を 1 回だけ rg で引き、それを含む #define を読んで、つなぐ形（型紙）を
// 引数の番号と固定の文字で持つ。次に、候補の関数の名前に合いうる型紙を持つマクロの使われ方を
// rg で引く。#define の中で使われていれば、そのマクロも（引数を置き換えた）型紙を持つ。
// コードの中で使われていれば、渡した引数で名前ができる。これを pasteMaxLevels 段まで繰り返す。
// 引数の外の名前（SH_PREFIX）は、ツリーの `#define SH_PREFIX pagetable` の値も試す。

const (
	pasteMaxLevels = 4  // マクロからマクロへ渡す段の数
	pasteMaxAlts   = 32 // 1 つの型紙から作る名前の数の上限（引数の候補の組み合わせ）
	pasteChunk     = 300
)

// pastePart は型紙の 1 つの部分。
type pastePart struct {
	kind byte // 'l' 固定の文字、'p' 引数（idx 番目）、'r' 名前（オブジェクト形式のマクロなら値になる）
	text string
	idx  int
}

type pasteTmpl []pastePart

// pasteMacro は型紙を持つマクロの定義 1 つ。
type pasteMacro struct {
	file string // root からの相対
	line int
	def  ppMacro
	// tmpls はこのマクロの展開の中で ## によってできる名前
	tmpls []pasteTmpl
	// val は展開の全体が 1 つの名前になるときの、その形（CppConcat(x,y) の x##y）
	val []pasteTmpl
}

func (m *pasteMacro) all() []pasteTmpl {
	return append(append([]pasteTmpl(nil), m.tmpls...), m.val...)
}

// pasteScan は ## の行を読んだ結果。startPasteScan が裏で作る。
type pasteScan struct {
	done   chan struct{}
	macros map[string][]*pasteMacro
	frags  []string // ## の左右の断片（前からの、引数 1 つで名前を作る形の確かめ）
	err    error
}

// startPasteScan はツリーの ## の行を読み始める。答えは wait で受け取る。
func (e *Engine) startPasteScan(ctx context.Context) *pasteScan {
	ps := &pasteScan{done: make(chan struct{}), macros: map[string][]*pasteMacro{}}
	go func() {
		defer close(ps.done)
		ms, err := search.Search(ctx, search.Options{
			Pattern: `##`, Dir: e.Root, Regex: false, CaseSensitive: true,
			FileGlob: sourceGlob, ContextLines: -1,
		})
		if err != nil {
			ps.err = err
			return
		}
		ps.frags = fragmentsOf(ms)
		seen := map[string]bool{}
		for _, m := range ms {
			lines, err := search.CachedLines(m.File)
			if err != nil {
				continue
			}
			start, text, ok := pasteDefineAt(lines, m.Line)
			if !ok {
				continue
			}
			key := m.File + ":" + strconv.Itoa(start)
			if seen[key] {
				continue
			}
			seen[key] = true
			d, ok := parseDefine(text)
			if !ok {
				continue
			}
			pm := &pasteMacro{file: e.Rel(m.File), line: start, def: d}
			evalPasteMacro(pm, nil)
			if len(pm.tmpls)+len(pm.val) > 0 {
				ps.macros[d.Name] = append(ps.macros[d.Name], pm)
			}
		}
	}()
	return ps
}

func (ps *pasteScan) wait() { <-ps.done }

// pasteDefineAt は line 行（1 始まり）を含む #define の頭の行と、継続行をつないだ元の文字。
func pasteDefineAt(lines []string, line int) (int, string, bool) {
	if line < 1 || line > len(lines) {
		return 0, "", false
	}
	start := line
	for start > 1 && strings.HasSuffix(strings.TrimRight(lines[start-2], " \t\r"), "\\") && line-start < 200 {
		start--
	}
	if !isDefineLine(lines[start-1]) {
		return 0, "", false
	}
	var b strings.Builder
	for i := start; i <= len(lines) && i < start+200; i++ {
		l := strings.TrimRight(lines[i-1], " \t\r")
		b.WriteString(l)
		b.WriteByte('\n')
		if !strings.HasSuffix(l, "\\") {
			break
		}
	}
	return start, b.String(), true
}

// evalPasteMacro は pm の本体から型紙を作る。known は型紙を持つ既知のマクロ（本体の中で
// 呼んでいれば、引数を置き換えてこのマクロの型紙にする）。
func evalPasteMacro(pm *pasteMacro, known map[string][]*pasteMacro) {
	params := map[string]int{}
	for i, p := range pm.def.Params {
		params[p] = i
	}
	body := pm.def.Body
	pm.tmpls, pm.val = nil, nil
	tmpls, used := pasteChains(body, params)
	pm.tmpls = append(pm.tmpls, tmpls...)
	// 本体がつなぎ 1 つだけなら、展開の全体がその名前
	if len(tmpls) == 1 && len(body) > 0 && used[0] && used[len(body)-1] {
		allUsed := true
		for i := range body {
			allUsed = allUsed && used[i]
		}
		if allUsed {
			pm.val = tmpls
			pm.tmpls = nil
		}
	}
	if known == nil {
		return
	}
	for i := 0; i < len(body); i++ {
		t := body[i]
		if t.kind != 'i' || used[i] {
			continue
		}
		ks := known[t.text]
		if len(ks) == 0 {
			continue
		}
		var got []pasteTmpl
		var vals []pasteTmpl
		end := i
		for _, k := range ks {
			args, closeAt, ok := pasteCallArgs(body, i, k)
			if !ok {
				continue
			}
			end = max(end, closeAt)
			av := make([][]pasteTmpl, len(args))
			for a := range args {
				av[a] = argValue(args[a], params, known)
			}
			for _, tt := range k.tmpls {
				got = append(got, substTmpl(tt, av)...)
			}
			for _, tt := range k.val {
				vals = append(vals, substTmpl(tt, av)...)
			}
		}
		pm.tmpls = append(pm.tmpls, got...)
		// 本体がこの呼び出しだけなら、値も受け継ぐ
		if i == 0 && end == len(body)-1 && len(tmpls) == 0 {
			pm.val = append(pm.val, vals...)
		} else {
			pm.tmpls = append(pm.tmpls, vals...)
		}
		i = end
	}
	pm.tmpls = dedupTmpls(pm.tmpls)
	pm.val = dedupTmpls(pm.val)
}

// pasteCallArgs は ts[i] の名前の、マクロ k としての引数。オブジェクト形式なら引数なし。
func pasteCallArgs(ts []ppTok, i int, k *pasteMacro) ([][]ppTok, int, bool) {
	if !k.def.Func {
		return nil, i, true
	}
	if i+1 >= len(ts) || ts[i+1].text != "(" {
		return nil, 0, false
	}
	return collectArgs(ts, i+1, &k.def)
}

// pasteChains は字句の並びの中の `a ## b ## c` を型紙にする。used は型紙に使った字句。
func pasteChains(ts []ppTok, params map[string]int) ([]pasteTmpl, []bool) {
	used := make([]bool, len(ts))
	var out []pasteTmpl
	for i := 0; i < len(ts); i++ {
		if i+2 >= len(ts) || !ts[i+1].paste {
			continue
		}
		j := i
		for j+2 < len(ts) && ts[j+1].paste {
			j += 2
		}
		var t pasteTmpl
		ok := true
		for k := i; k <= j; k += 2 {
			tk := ts[k]
			switch tk.kind {
			case 'i':
				if idx, isP := params[tk.text]; isP {
					t = append(t, pastePart{kind: 'p', idx: idx})
				} else {
					t = append(t, pastePart{kind: 'l', text: tk.text})
				}
			case 'n':
				t = append(t, pastePart{kind: 'l', text: tk.text})
			default:
				ok = false // `, ## __VA_ARGS__` などは名前を作らない
			}
		}
		for k := i; k <= j; k++ {
			used[k] = true
		}
		if ok {
			out = append(out, t)
		}
		i = j
	}
	return out, used
}

// argValue は引数の字句を、値の候補にする。読めない形（式、知らない呼び出し）は nil。
// params が nil のとき（コードの中の呼び出し）の名前は、そのまま固定の文字にする。
func argValue(ts []ppTok, params map[string]int, known map[string][]*pasteMacro) []pasteTmpl {
	switch {
	case len(ts) == 0:
		return []pasteTmpl{{}}
	case len(ts) == 1:
		t := ts[0]
		switch t.kind {
		case 'n':
			return []pasteTmpl{{{kind: 'l', text: t.text}}}
		case 'i':
			if idx, ok := params[t.text]; ok {
				return []pasteTmpl{{{kind: 'p', idx: idx}}}
			}
			if params == nil {
				return []pasteTmpl{{{kind: 'l', text: t.text}}}
			}
			return []pasteTmpl{{{kind: 'r', text: t.text}}}
		}
		return nil
	}
	if ch, used := pasteChains(ts, params); len(ch) == 1 && used[0] && used[len(ts)-1] {
		return ch
	}
	if ts[0].kind == 'i' && ts[1].text == "(" {
		for _, k := range known[ts[0].text] {
			args, closeAt, ok := pasteCallArgs(ts, 0, k)
			if !ok || closeAt != len(ts)-1 || len(k.val) == 0 {
				continue
			}
			av := make([][]pasteTmpl, len(args))
			for a := range args {
				av[a] = argValue(args[a], params, known)
			}
			var out []pasteTmpl
			for _, v := range k.val {
				out = append(out, substTmpl(v, av)...)
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return nil
}

// substTmpl は型紙の引数を av（引数ごとの値の候補）で置き換える。読めない引数を使う型紙は捨てる。
func substTmpl(t pasteTmpl, av [][]pasteTmpl) []pasteTmpl {
	outs := []pasteTmpl{{}}
	for _, p := range t {
		if p.kind != 'p' {
			for i := range outs {
				outs[i] = append(outs[i], p)
			}
			continue
		}
		if p.idx >= len(av) || av[p.idx] == nil {
			return nil
		}
		var next []pasteTmpl
		for _, o := range outs {
			for _, v := range av[p.idx] {
				if len(next) >= pasteMaxAlts {
					break
				}
				n := append(append(pasteTmpl(nil), o...), v...)
				next = append(next, n)
			}
		}
		outs = next
	}
	for i := range outs {
		outs[i] = mergeLits(outs[i])
	}
	return outs
}

// mergeLits は隣り合う固定の文字を 1 つにする。
func mergeLits(t pasteTmpl) pasteTmpl {
	var out pasteTmpl
	for _, p := range t {
		if p.kind == 'l' && p.text == "" {
			continue
		}
		if p.kind == 'l' && len(out) > 0 && out[len(out)-1].kind == 'l' {
			out[len(out)-1].text += p.text
			continue
		}
		out = append(out, p)
	}
	return out
}

func tmplKey(t pasteTmpl) string {
	var b strings.Builder
	for _, p := range t {
		b.WriteByte(p.kind)
		if p.kind == 'p' {
			b.WriteString(strconv.Itoa(p.idx))
		} else {
			b.WriteString(p.text)
		}
		b.WriteByte(0)
	}
	return b.String()
}

func dedupTmpls(ts []pasteTmpl) []pasteTmpl {
	seen := map[string]bool{}
	var out []pasteTmpl
	for _, t := range ts {
		if len(t) == 0 {
			continue
		}
		if k := tmplKey(t); !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	return out
}

// tmplCanMatch は、引数と名前の部分を何にでもなるとみたとき、型紙が name になりうるか。
// 固定の文字が 1 つも無い型紙（x##y）は何にでもなる。
func tmplCanMatch(t pasteTmpl, name string) bool {
	pos := 0
	for i, p := range t {
		if p.kind != 'l' {
			continue
		}
		if i == 0 {
			if !strings.HasPrefix(name, p.text) {
				return false
			}
			pos = len(p.text)
			continue
		}
		if i == len(t)-1 {
			return len(name)-len(p.text) >= pos && strings.HasSuffix(name, p.text)
		}
		k := strings.Index(name[pos:], p.text)
		if k < 0 {
			return false
		}
		pos += k + len(p.text)
	}
	if len(t) > 0 && t[len(t)-1].kind == 'l' {
		return pos == len(name)
	}
	return true
}

// pasteSite は名前を作る所（理由として見せる）。
type pasteSite struct {
	macro string
	file  string
	line  int
}

// pastedNames は names（候補の関数の名前）のうち、ツリーのマクロが ## で作るもの → 作る所
// （ファイルと行の順）。
func (e *Engine) pastedNames(ctx context.Context, ps *pasteScan, names []string) map[string][]pasteSite {
	return e.pastedNamesWith(ctx, ps, names, false)
}

// pastedNamesWith は pastedNames。needLit なら、名前の一部を固定の文字として ## でつなぐ型紙を
// 持つマクロからだけ使われ方を辿る（`a##b` のように引数だけをつなぐ __PASTE は、木の至る所で
// 使われていて、その全部を読むと数秒かかる）。1 つの名前の呼び出し元を探すときの前置きの
// 確かめ（名前の断片を ## でつなぐ行があるか）と同じ前提。
func (e *Engine) pastedNamesWith(ctx context.Context, ps *pasteScan, names []string, needLit bool) map[string][]pasteSite {
	out := map[string][]pasteSite{}
	ps.wait()
	if ps.err != nil || len(names) == 0 {
		return out
	}
	known := map[string][]*pasteMacro{}
	for k, v := range ps.macros {
		known[k] = v
	}
	relevant := func(m *pasteMacro) bool {
		for _, t := range m.all() {
			for _, n := range names {
				if tmplCanMatch(t, n) && (!needLit || tmplHasLitOf(t, n)) {
					return true
				}
			}
		}
		return false
	}
	// 名前ができる所: 型紙（引数を置き換えたもの、'l' と 'r' だけ）と、その場所
	type made struct {
		t    pasteTmpl
		site pasteSite
	}
	var produced []made
	addConcrete := func(m *pasteMacro, name string) {
		for _, t := range m.all() {
			if !tmplHasParam(t) {
				produced = append(produced, made{t, pasteSite{name, m.file, m.line}})
			}
		}
	}
	codes := map[string][]string{}
	codeOf := func(file string, lines []string) []string {
		c, ok := codes[file]
		if !ok {
			c = search.CodeLines(lines)
			codes[file] = c
		}
		return c
	}
	var frontier []string
	// 読んだ #define（ファイルと行）→ その定義。## を持つ定義が、後で見つかる別のマクロを
	// 呼ぶこともあるので（KERNEL_ATTR_RO は `_name##_attr` と __ATTR_RO(_name)）、
	// 使われ方の中で出会ったら読み直す
	byKey := map[string]*pasteMacro{}
	for name, ms := range known {
		for _, m := range ms {
			byKey[m.file+":"+strconv.Itoa(m.line)] = m
			if !m.def.Func {
				addConcrete(m, name)
				continue
			}
		}
		for _, m := range ms {
			if m.def.Func && relevant(m) {
				frontier = append(frontier, name)
				break
			}
		}
	}
	for level := 0; level < pasteMaxLevels && len(frontier) > 0 && ctx.Err() == nil; level++ {
		sort.Strings(frontier)
		inFrontier := map[string]bool{}
		for _, f := range frontier {
			inFrontier[f] = true
		}
		var derived []*pasteMacro
		inDerived := map[*pasteMacro]bool{}
		type callKey struct {
			km *pasteMacro
			s  string
		}
		seenCall := map[callKey]bool{}
		for i := 0; i < len(frontier); i += pasteChunk {
			part := frontier[i:min(i+pasteChunk, len(frontier))]
			alts := make([]string, len(part))
			for k, p := range part {
				alts[k] = regexp.QuoteMeta(p)
			}
			ms, err := search.Search(ctx, search.Options{
				Pattern: `\b(` + strings.Join(alts, "|") + `)\b`, Dir: e.Root, Regex: true, CaseSensitive: true,
				FileGlob: sourceGlob, ContextLines: -1,
			})
			if err != nil {
				continue
			}
			for _, m := range ms {
				lines, err := search.CachedLines(m.File)
				if err != nil || m.Line < 1 || m.Line > len(lines) {
					continue
				}
				if start, text, ok := pasteDefineAt(lines, m.Line); ok {
					rel := e.Rel(m.File)
					key := rel + ":" + strconv.Itoa(start)
					d, ok := byKey[key]
					if !ok {
						pd, okp := parseDefine(text)
						if !okp {
							continue
						}
						d = &pasteMacro{file: rel, line: start, def: pd}
						byKey[key] = d
					}
					if !inDerived[d] {
						inDerived[d] = true
						derived = append(derived, d)
					}
					continue
				}
				// コードの中の呼び出し。引数が次の行に続くことがある
				code := codeOf(m.File, lines)
				var b strings.Builder
				for k := m.Line; k <= len(code) && k < m.Line+15; k++ {
					b.WriteString(code[k-1])
					b.WriteByte('\n')
				}
				ts := lexPP(b.String())
				// 呼び出しの頭はこの行にあるものだけ（次の行のものは、その行の一致で読む）
				first := len(lexPP(code[m.Line-1]))
				for k := 0; k < len(ts) && k < first; k++ {
					t := ts[k]
					if t.kind != 'i' || !inFrontier[t.text] {
						continue
					}
					for _, km := range known[t.text] {
						if !km.def.Func {
							continue
						}
						args, closeAt, ok := pasteCallArgs(ts, k, km)
						if !ok {
							continue
						}
						ck := callKey{km, e.Rel(m.File) + ":" + strconv.Itoa(m.Line) + "\x00" + renderPP(ts[k:closeAt+1])}
						if seenCall[ck] {
							continue
						}
						seenCall[ck] = true
						av := make([][]pasteTmpl, len(args))
						for a := range args {
							av[a] = argValue(args[a], nil, known)
						}
						for _, tt := range km.all() {
							for _, c := range substTmpl(tt, av) {
								produced = append(produced, made{c, pasteSite{t.text, e.Rel(m.File), m.Line}})
							}
						}
					}
				}
			}
		}
		// #define の中で使われていたマクロは、引数を置き換えた型紙を持つ。同じ段の中で
		// 互いを呼ぶこともあるので、先に名前を登録してから 2 回読む
		var next []string
		before := make([]int, len(derived))
		for i, d := range derived {
			before[i] = len(d.tmpls) + len(d.val)
		}
		for pass := 0; pass < 2; pass++ {
			for _, d := range derived {
				evalPasteMacro(d, known)
			}
			for _, d := range derived {
				if len(d.tmpls)+len(d.val) == 0 {
					continue
				}
				dup := false
				for _, k := range known[d.def.Name] {
					dup = dup || k == d
				}
				if !dup {
					known[d.def.Name] = append(known[d.def.Name], d)
				}
			}
		}
		nextSeen := map[string]bool{}
		for i, d := range derived {
			// 型紙が増えなかった定義（前の段で読んだまま）は、もう一度使われ方を引かない
			if len(d.tmpls)+len(d.val) <= before[i] {
				continue
			}
			if !d.def.Func {
				addConcrete(d, d.def.Name)
				continue
			}
			if !nextSeen[d.def.Name] && relevant(d) {
				nextSeen[d.def.Name] = true
				next = append(next, d.def.Name)
			}
		}
		frontier = next
	}
	// 引数の外の名前（SH_PREFIX）の値を、ツリーの `#define SH_PREFIX pagetable` から引く
	refs := map[string]bool{}
	for _, p := range produced {
		for _, part := range p.t {
			if part.kind == 'r' {
				refs[part.text] = true
			}
		}
	}
	vals := e.objectMacroValues(ctx, refs)
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	seen := map[pasteSite]map[string]bool{}
	for _, p := range produced {
		for _, s := range expandRefs(p.t, vals) {
			if want[s] && !seen[p.site][s] {
				if seen[p.site] == nil {
					seen[p.site] = map[string]bool{}
				}
				seen[p.site][s] = true
				out[s] = append(out[s], p.site)
			}
		}
	}
	for _, ss := range out {
		sort.Slice(ss, func(i, j int) bool {
			if ss[i].file != ss[j].file {
				return ss[i].file < ss[j].file
			}
			return ss[i].line < ss[j].line
		})
	}
	return out
}

// tmplHasLitOf は型紙 t が、name の一部になる固定の文字（2 文字以上）を持つか。
func tmplHasLitOf(t pasteTmpl, name string) bool {
	for _, p := range t {
		if p.kind == 'l' && len(p.text) >= 2 && strings.Contains(name, p.text) {
			return true
		}
	}
	return false
}

func tmplHasParam(t pasteTmpl) bool {
	for _, p := range t {
		if p.kind == 'p' {
			return true
		}
	}
	return false
}

// expandRefs は 'l' と 'r' だけの型紙を名前にする。'r' はその名前そのものか、マクロの値。
func expandRefs(t pasteTmpl, vals map[string][]string) []string {
	outs := []string{""}
	for _, p := range t {
		var alts []string
		switch p.kind {
		case 'l':
			alts = []string{p.text}
		case 'r':
			alts = append([]string{p.text}, vals[p.text]...)
		default:
			return nil
		}
		var next []string
		for _, o := range outs {
			for _, a := range alts {
				if len(next) < pasteMaxAlts*4 {
					next = append(next, o+a)
				}
			}
		}
		outs = next
	}
	return outs
}

var reObjDefine = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_]\w*)\s+([A-Za-z_]\w*)\s*(?:/[*/].*)?$`)

// objectMacroValues は names のオブジェクト形式のマクロのうち、値が名前 1 つのものの値（全部の定義）。
func (e *Engine) objectMacroValues(ctx context.Context, names map[string]bool) map[string][]string {
	out := map[string][]string{}
	var alts []string
	for n := range names {
		alts = append(alts, regexp.QuoteMeta(n))
	}
	sort.Strings(alts)
	for i := 0; i < len(alts); i += pasteChunk {
		part := alts[i:min(i+pasteChunk, len(alts))]
		ms, err := search.Search(ctx, search.Options{
			Pattern: `^\s*#\s*define\s+(` + strings.Join(part, "|") + `)\s+\w+`, Dir: e.Root, Regex: true, CaseSensitive: true,
			FileGlob: sourceGlob, ContextLines: -1,
		})
		if err != nil {
			continue
		}
		for _, m := range ms {
			if g := reObjDefine.FindStringSubmatch(strings.TrimRight(m.Text, "\r\n")); g != nil && names[g[1]] {
				out[g[1]] = append(out[g[1]], g[2])
			}
		}
	}
	return out
}

// fragmentsOf は ## の行から、つなぐ名前の断片（`_name##_map_lookup_batch` の
// `_map_lookup_batch`）を取る。
func fragmentsOf(ms []model.Match) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range ms {
		for _, re := range []*regexp.Regexp{rePastedAfter, rePastedBefore} {
			for _, g := range re.FindAllStringSubmatch(m.Text, -1) {
				// 短い断片はマクロの引数の名前（x##_fn の x）のことが多い。`_` を含むもの
				// （op_##n の op_、x##_fn の _fn）は短くても名前の一部
				if f := g[1]; !seen[f] && pastedPart(f) {
					seen[f] = true
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// markPastedNames は fs のうち、マクロが ## で作る名前に Maybe を付ける。型紙で作れる名前が
// 見つからないものは、前からの確かめ（断片で始まるか終わり、残りをどこかでマクロの引数として
// 渡している）に回す。
//
// local は fs が static 関数のとき。static 関数の名前を作れるのは、同じファイルの中か、
// ヘッダー（取り込まれて同じファイルの一部になる）で作る名前だけ。
func (e *Engine) markPastedNames(ctx context.Context, ps *pasteScan, fs []UnusedFunc, local bool) {
	var names []string
	for _, f := range fs {
		names = append(names, f.Func)
	}
	got := e.pastedNames(ctx, ps, names)
	var rest []int
	for i := range fs {
		found := false
		for _, s := range got[fs[i].Func] {
			if local && s.file != fs[i].File && !isHeader(s.file) {
				continue
			}
			fs[i].Maybe = "a macro builds the name with ## (" + s.macro + " at " + s.file + ":" + strconv.Itoa(s.line) + ")"
			found = true
			break
		}
		if !found {
			rest = append(rest, i)
		}
	}
	if ps.err != nil || len(rest) == 0 {
		return
	}
	sub := make([]UnusedFunc, len(rest))
	cands := make([][]pasteCand, len(rest))
	for k, i := range rest {
		sub[k] = fs[i]
		cands[k] = pasteCands(fs[i].Func, ps.frags)
	}
	e.markPasted(ctx, sub, cands)
	for k, i := range rest {
		fs[i].Maybe = sub[k].Maybe
	}
}

// pastedCallers は、名前で呼んでいる所が無い関数について、マクロが ## で名前を作っている
// 所（`static DEF_SCSI_QCMD(bfad_im_queuecommand)` の展開が `func_name##_lck(cmd)` を呼ぶ）を
// 呼び出し元の行として返す。行は、マクロを呼んでいる関数（関数の外なら空）。
func (e *Engine) pastedCallers(ctx context.Context, name string) []CallerNode {
	// ツリーの ## を全部読むのは重い（大きなツリーで数秒）。先に、名前の頭か終わりの断片を
	// ## でつなぐ行があるかだけを 1 回の検索で確かめる
	var pre, post []string
	for i := 1; i < len(name); i++ {
		if name[i] != '_' && name[i-1] != '_' {
			continue
		}
		if p := name[:i]; pastedPart(p) {
			pre = append(pre, regexp.QuoteMeta(p))
		}
		if s := name[i:]; pastedPart(s) {
			post = append(post, regexp.QuoteMeta(s))
		}
	}
	var alts []string
	if len(post) > 0 {
		alts = append(alts, `##\s*(?:`+strings.Join(post, "|")+`)\b`)
	}
	if len(pre) > 0 {
		alts = append(alts, `\b(?:`+strings.Join(pre, "|")+`)\s*##`)
	}
	if len(alts) == 0 {
		return nil
	}
	// ## の行の読み込みは、確かめと並べて始めておく（確かめが外れたら止める）
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ps := e.startPasteScan(sctx)
	ms, err := search.Search(ctx, search.Options{
		Pattern: strings.Join(alts, "|"), Dir: e.Root, Regex: true, CaseSensitive: true,
		FileGlob: sourceGlob, ContextLines: -1, MaxResults: 1,
	})
	if err != nil || len(ms) == 0 {
		return nil
	}
	got := e.pastedNamesWith(ctx, ps, []string{name}, true)
	var out []CallerNode
	for _, s := range got[name] {
		abs := e.Abs(s.file)
		lines, err := search.CachedLines(abs)
		if err != nil || s.line < 1 || s.line > len(lines) {
			continue
		}
		n := CallerNode{File: e.Rel(abs), CallLine: s.line, Indirect: true, Pasted: s.macro,
			Text: strings.TrimSpace(lines[s.line-1]), Stop: "pasted"}
		for _, r := range search.CachedFunctionRanges(abs) {
			// 関数の見出しより前の行（`static DEF_SCSI_QCMD(f)` の次に関数があるとき）は関数の外
			if r.Start <= s.line && s.line <= r.End && !r.Table && s.line >= signatureNameLine(lines, r) {
				n.Func, n.Line = r.Name, r.Start
			}
		}
		out = append(out, n)
	}
	return out
}
