package search

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kbuild のビルドのファイル（ディレクトリごとの Kbuild か Makefile）から、ソースのファイルが
// どの設定のときにビルドされるかを読む。#if と違い、ファイルまるごとの条件:
//
//	obj-$(CONFIG_EXT4_FS) += ext4.o          ext4.o は CONFIG_EXT4_FS のときだけ
//	ext4-$(CONFIG_FS_VERITY) += verity.o     verity.o は ext4.o の部品で、CONFIG_FS_VERITY のときだけ
//	obj-$(CONFIG_SCSI) += scsi/              scsi/ の中はまるごと CONFIG_SCSI のときだけ
//
// ファイルの置き場所から、同じディレクトリのビルドのファイルで .o の名前を探し、部品
// （foo-y、foo-objs、foo-$(CONFIG_X)）なら foo.o を探し直し、ディレクトリを並べている
// 上のディレクトリのビルドのファイルへと上っていく。ifeq / ifdef の中の行は、その条件も掛ける。
//
// 読めない書き方（$(subst ...) の条件、変数を通した並び、ビルドのファイルに名前が無い）は
// 「分からない」にし、「ビルドされる」「されない」とは言わない。Kbuild の書き方でない
// ツリー（autotools、CMake など）では何も言わない（ファイルの条件は無い、ではなく、読まない）。
// 上のディレクトリのビルドのファイルがツリーに無い（一部だけのツリー）ときは、そこで止めて
// その旨を Stop に書く。

// GateExpr はビルドのファイルの条件の式。
type GateExpr struct {
	// Op は "atom"、"and"、"or"、"not"、"true"、"false"、"unknown"
	Op string
	// Name は atom の設定の名前（CONFIG_X）
	Name string
	// Mode は atom の読み方。'e' は y か m（ビルドされる）、'y' は y だけ、'm' は m だけ
	Mode byte
	// Why は unknown の理由（読めなかった書き方）
	Why  string
	Args []*GateExpr
}

var (
	gateTrue  = &GateExpr{Op: "true"}
	gateFalse = &GateExpr{Op: "false"}
)

func gateUnknown(why string) *GateExpr { return &GateExpr{Op: "unknown", Why: why} }

func gateAtom(name string, mode byte) *GateExpr {
	return &GateExpr{Op: "atom", Name: name, Mode: mode}
}

func gateNot(x *GateExpr) *GateExpr {
	switch x.Op {
	case "true":
		return gateFalse
	case "false":
		return gateTrue
	case "not":
		return x.Args[0]
	case "unknown":
		return x // 分からないものの否定も分からない
	}
	return &GateExpr{Op: "not", Args: []*GateExpr{x}}
}

func gateJoin(op string, xs ...*GateExpr) *GateExpr {
	var args []*GateExpr
	for _, x := range xs {
		if x == nil {
			continue
		}
		switch {
		case op == "and" && x.Op == "true", op == "or" && x.Op == "false":
			continue
		case op == "and" && x.Op == "false":
			return gateFalse
		case op == "or" && x.Op == "true":
			return gateTrue
		case x.Op == op:
			args = append(args, x.Args...)
			continue
		}
		args = append(args, x)
	}
	switch len(args) {
	case 0:
		if op == "and" {
			return gateTrue
		}
		return gateFalse
	case 1:
		return args[0]
	}
	return &GateExpr{Op: op, Args: args}
}

// String は条件を短く書く（CONFIG_X、CONFIG_X=y、!CONFIG_X、A && B）。
func (x *GateExpr) String() string {
	switch x.Op {
	case "true":
		return "always"
	case "false":
		return "never"
	case "unknown":
		return "unknown (" + x.Why + ")"
	case "atom":
		switch x.Mode {
		case 'y':
			return x.Name + "=y"
		case 'm':
			return x.Name + "=m"
		}
		return x.Name
	case "not":
		if a := x.Args[0]; a.Op == "atom" && (a.Mode == 'y' || a.Mode == 'm') {
			return a.Name + "!=" + string(a.Mode) // !CONFIG_X=y は読みにくい
		}
		s := x.Args[0].String()
		if x.Args[0].Op == "and" || x.Args[0].Op == "or" {
			s = "(" + s + ")"
		}
		return "!" + s
	}
	sep := " && "
	if x.Op == "or" {
		sep = " || "
	}
	var parts []string
	for _, a := range x.Args {
		s := a.String()
		if (a.Op == "and" || a.Op == "or") && a.Op != x.Op {
			s = "(" + s + ")"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, sep)
}

// Names は式の中の設定の名前。
func (x *GateExpr) Names() []string {
	var out []string
	var walk func(*GateExpr)
	walk = func(y *GateExpr) {
		if y.Op == "atom" {
			out = append(out, y.Name)
		}
		for _, a := range y.Args {
			walk(a)
		}
	}
	walk(x)
	return out
}

// GateFrame はファイルまるごとの条件の 1 段（ビルドのファイルの 1 行）。
type GateFrame struct {
	// At はビルドのファイルと行（root からの相対、/ 区切り）。条件が複数の行に分かれる
	// （同じ .o を 2 つの行で並べる）ときは最初の行
	At string `json:"at"`
	// Text はその行（長ければ詰める）
	Text string `json:"text"`
	// Cond は条件（String の形）
	Cond string `json:"cond"`
	// More は同じ段のほかの行の数（条件は || でつないである）
	More int `json:"more,omitempty"`

	expr *GateExpr
}

// Expr は条件の式。
func (f GateFrame) Expr() *GateExpr { return f.expr }

// FileGate はソースのファイルがビルドされる条件（外側のディレクトリから）。どの段も
// 満たされたときだけビルドされる。
type FileGate struct {
	// Frames は条件のある段（いつもビルドされる段 obj-y は入れない）
	Frames []GateFrame `json:"frames,omitempty"`
	// Stop は上のディレクトリを読めずに止めた理由（ツリーに無いビルドのファイルなど）。
	// 空なら一番上まで読んだ
	Stop string `json:"stop,omitempty"`
	// Unread はビルドのファイルがツリーに無く、条件を読めなかった上のディレクトリ
	// （root からの相対、/ で終わる）。そこの条件が掛かるかもしれない
	Unread []string `json:"unread,omitempty"`
}

// Expr は段をすべて && でつないだ式。
func (g *FileGate) Expr() *GateExpr {
	var xs []*GateExpr
	for _, f := range g.Frames {
		xs = append(xs, f.expr)
	}
	return gateJoin("and", xs...)
}

// mkAssign はビルドのファイルの 1 つの代入（obj-y += a.o b.o）。
type mkAssign struct {
	line  int
	text  string
	lhs   string
	words []string
	ctx   *GateExpr // 囲む ifeq / ifdef の条件（無ければ nil）
}

// mkFile は読んだビルドのファイル。
type mkFile struct {
	rel     string // root からの相対
	kbuild  bool   // obj-y / obj-$(CONFIG_X) などの Kbuild の書き方がある
	assigns []mkAssign
}

var (
	reMkLHS      = regexp.MustCompile(`^(.+?)-(y|m|n|objs|\$[({]([A-Za-z0-9_]+)[)}]|)$`)
	reMkCondVar  = regexp.MustCompile(`^\$[({](CONFIG_[A-Za-z0-9_]+)[)}]$`)
	reMkIfdef    = regexp.MustCompile(`^(ifdef|ifndef)\s+(CONFIG_[A-Za-z0-9_]+)$`)
	reMkIfeq     = regexp.MustCompile(`^(ifeq|ifneq)\s*\(\s*\$[({](CONFIG_[A-Za-z0-9_]+)[)}]\s*,\s*([ymn]?)\s*\)$`)
	reMkIfeqQ    = regexp.MustCompile(`^(ifeq|ifneq)\s+["']\$[({](CONFIG_[A-Za-z0-9_]+)[)}]["']\s+["']([ymn]?)["']$`)
	reMkRuleLine = regexp.MustCompile(`^[^\s=#][^=]*:([^=]|$)`)
)

// kbuildDirPrefixes はディレクトリ（dir/）を並べる変数の頭。一番上のビルドのファイルは
// core-y や drivers-y でもディレクトリを並べる。
var kbuildDirPrefixes = map[string]bool{"obj": true, "subdir": true, "core": true, "drivers": true, "libs": true, "net": true, "virt": true, "init": true, "lib": true}

// kbuildOther は .o を並べてもビルドの決め手にならない変数の頭（部品の名前と取り違えない）。
var kbuildOther = map[string]bool{"extra": true, "always": true, "targets": true, "hostprogs": true, "userprogs": true,
	"clean-files": true, "clean": true, "header-test": true, "no-header-test": true, "generic": true, "mandatory": true,
	"ccflags": true, "asflags": true, "ldflags": true, "subdir-ccflags": true, "subdir-asflags": true, "cflags": true}

// parseMakefile は Kbuild のビルドのファイルを読む。
func parseMakefile(lines []string, rel string) *mkFile {
	mf := &mkFile{rel: rel}
	type ifFrame struct {
		prev []*GateExpr // それまでの枝の条件（else で否定する。else ifeq の条件はその分だけ）
		cur  *GateExpr
	}
	var stack []ifFrame
	ctx := func() *GateExpr {
		if len(stack) == 0 {
			return nil
		}
		var xs []*GateExpr
		for _, f := range stack {
			xs = append(xs, f.cur)
		}
		return gateJoin("and", xs...)
	}
	parseCond := func(s string) *GateExpr {
		s = strings.TrimSpace(s)
		if m := reMkIfdef.FindStringSubmatch(s); m != nil {
			x := gateAtom(m[2], 'e')
			if m[1] == "ifndef" {
				return gateNot(x)
			}
			return x
		}
		m := reMkIfeq.FindStringSubmatch(s)
		if m == nil {
			m = reMkIfeqQ.FindStringSubmatch(s)
		}
		if m == nil {
			return gateUnknown("make condition " + clipMk(s))
		}
		var x *GateExpr
		switch m[3] {
		case "y":
			x = gateAtom(m[2], 'y')
		case "m":
			x = gateAtom(m[2], 'm')
		default: // "" か "n": 設定されていない
			x = gateNot(gateAtom(m[2], 'e'))
		}
		if m[1] == "ifneq" {
			return gateNot(x)
		}
		return x
	}
	inRule := false
	for i := 0; i < len(lines); i++ {
		start := i
		raw := lines[i]
		for strings.HasSuffix(strings.TrimRight(raw, " \t\r"), `\`) && i+1 < len(lines) {
			i++
			raw = strings.TrimSuffix(strings.TrimRight(raw, " \t\r"), `\`) + " " + lines[i]
		}
		if strings.HasPrefix(raw, "\t") && inRule {
			continue // 規則のコマンドの行
		}
		t := strings.TrimSpace(stripMkComment(raw))
		if t == "" {
			inRule = false
			continue
		}
		word := t
		if k := strings.IndexAny(t, " \t("); k >= 0 {
			word = t[:k]
		}
		switch word {
		case "ifeq", "ifneq", "ifdef", "ifndef":
			c := parseCond(t)
			stack = append(stack, ifFrame{prev: []*GateExpr{c}, cur: c})
			continue
		case "else":
			if n := len(stack); n > 0 {
				f := &stack[n-1]
				var negs []*GateExpr
				for _, p := range f.prev {
					negs = append(negs, gateNot(p))
				}
				if rest := strings.TrimSpace(strings.TrimPrefix(t, "else")); rest != "" {
					c := parseCond(rest)
					f.prev = append(f.prev, c)
					negs = append(negs, c)
				}
				f.cur = gateJoin("and", negs...)
			}
			continue
		case "endif":
			if n := len(stack); n > 0 {
				stack = stack[:n-1]
			}
			continue
		}
		lhs, rhs, ok := splitMkAssign(t)
		if !ok {
			if reMkRuleLine.MatchString(t) {
				inRule = true
			}
			continue
		}
		inRule = false
		if lm := reMkLHS.FindStringSubmatch(lhs); lm != nil && (lm[1] == "obj" || lm[1] == "lib" || lm[1] == "subdir") {
			mf.kbuild = true
		}
		mf.assigns = append(mf.assigns, mkAssign{line: start + 1, text: clipMk(t), lhs: lhs, words: strings.Fields(rhs), ctx: ctx()})
	}
	return mf
}

// splitMkAssign は make の代入の行（obj-$(subst m,y,$(CONFIG_X)) += a.o）を左辺と右辺に分ける。
// 左辺の $(...) の中の空白や : は左辺のうち。代入でなければ ok は偽。
func splitMkAssign(t string) (lhs, rhs string, ok bool) {
	for _, kw := range []string{"export ", "override "} {
		t = strings.TrimPrefix(t, kw)
	}
	depth := 0
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch {
		case c == '(' || c == '{':
			depth++
		case c == ')' || c == '}':
			depth--
		case depth > 0:
		case c == ' ' || c == '\t' || c == '+' || c == ':' || c == '?' || c == '=' || c == '!':
			lhs = t[:i]
			rest := strings.TrimLeft(t[i:], " \t")
			for _, op := range []string{"+=", "::=", ":=", "?=", "!=", "="} {
				if r, found := strings.CutPrefix(rest, op); found {
					if lhs == "" {
						return "", "", false
					}
					return lhs, r, true
				}
			}
			return "", "", false
		}
	}
	return "", "", false
}

// stripMkComment は make の行の # から後ろを外す（\# は文字）。
func stripMkComment(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && (i == 0 || s[i-1] != '\\') {
			return s[:i]
		}
	}
	return s
}

func clipMk(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 80 {
		return s[:77] + "..."
	}
	return s
}

// lhsCond は代入の左辺（obj-$(CONFIG_X)）を、頭（obj）と条件に分ける。読めない形なら ok は偽。
func lhsCond(lhs string) (prefix string, cond *GateExpr, ok bool) {
	m := reMkLHS.FindStringSubmatch(lhs)
	if m == nil {
		return "", nil, false
	}
	switch suf := m[2]; {
	case suf == "y" || suf == "m" || suf == "objs":
		return m[1], gateTrue, true
	case suf == "n" || suf == "":
		return m[1], gateFalse, true
	case reMkCondVar.MatchString(suf):
		return m[1], gateAtom(m[3], 'e'), true
	}
	return m[1], gateUnknown(lhs + " is not a CONFIG_ option"), true
}

// KbuildReader はツリーのビルドのファイルを読んで、ファイルごとの条件を控える。
type KbuildReader struct {
	root string

	mu    sync.Mutex
	files map[string]*mkCached // ビルドのファイルの絶対の道 → 読んだもの
	gates map[string]*gateCached
}

type mkCached struct {
	stamp fileStamp
	mf    *mkFile // 無いファイルは nil
}

type gateCached struct {
	gate *FileGate
	at   time.Time
	deps map[string]fileStamp // 読んだ（無かったものも）ビルドのファイルの印
}

// gateRecheck は控えた条件の元のビルドのファイルを見直すまでの間。
const gateRecheck = 2 * time.Second

// NewKbuildReader は root のツリーを読む KbuildReader を作る。
func NewKbuildReader(root string) *KbuildReader {
	return &KbuildReader{root: root, files: map[string]*mkCached{}, gates: map[string]*gateCached{}}
}

// kbuildSourceExt はビルドのファイルで .o になるソースの拡張子。
var kbuildSourceExt = map[string]bool{".c": true, ".S": true, ".s": true, ".rs": true}

// Gate は abs のファイルがビルドされる条件を返す。Kbuild のツリーでなければ（または
// ヘッダーなど .o にならないファイルなら）nil。
func (k *KbuildReader) Gate(abs string) *FileGate {
	if k == nil || !kbuildSourceExt[filepath.Ext(abs)] {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if c, ok := k.gates[abs]; ok {
		if time.Since(c.at) < gateRecheck {
			return c.gate
		}
		same := true
		for p, s := range c.deps {
			if statStamp(p) != s {
				same = false
				break
			}
		}
		if same {
			c.at = time.Now()
			return c.gate
		}
	}
	deps := map[string]fileStamp{}
	g := k.gateOf(abs, deps)
	if len(k.gates) > 20000 {
		k.gates = map[string]*gateCached{}
	}
	k.gates[abs] = &gateCached{gate: g, at: time.Now(), deps: deps}
	return g
}

// makefileIn は dir のビルドのファイル（Kbuild があればそれ、無ければ Makefile）を読む。
func (k *KbuildReader) makefileIn(dir string, deps map[string]fileStamp) *mkFile {
	for _, name := range []string{"Kbuild", "Makefile"} {
		p := filepath.Join(dir, name)
		st := statStamp(p)
		deps[p] = st
		if !st.ok {
			continue
		}
		if c, ok := k.files[p]; ok && c.stamp == st {
			return c.mf
		}
		var mf *mkFile
		if lines, err := cachedLines(p); err == nil {
			rel, _ := filepath.Rel(k.root, p)
			mf = parseMakefile(lines, filepath.ToSlash(rel))
		}
		k.files[p] = &mkCached{stamp: st, mf: mf}
		return mf
	}
	return nil
}

// listing は 1 つのビルドのファイルで word を並べている代入。
type listing struct {
	a      mkAssign
	prefix string
	cond   *GateExpr // 左辺の条件と囲む ifeq の条件
}

// top なら（一番上のビルドのファイル）囲む ifeq は見ない。そこの ifeq はビルドの手順
// （need-sub-make、KBUILD_EXTMOD など）を分けるもので、設定ではない。
func (mf *mkFile) listings(word string, top bool) []listing {
	var out []listing
	for _, a := range mf.assigns {
		if top {
			a.ctx = nil
		}
		found := false
		for _, w := range a.words {
			if w == word || strings.TrimPrefix(w, "./") == word {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		prefix, cond, ok := lhsCond(a.lhs)
		if !ok {
			// 左辺が読めない（$(subst m,y,$(CONFIG_X)) など）
			out = append(out, listing{a: a, prefix: "?", cond: gateJoin("and", a.ctx, gateUnknown(clipMk(a.lhs)))})
			continue
		}
		if kbuildOther[prefix] || strings.ContainsAny(prefix, "$(") {
			continue
		}
		out = append(out, listing{a: a, prefix: prefix, cond: gateJoin("and", a.ctx, cond)})
	}
	return out
}

// chain は段の並び（外側から）。
type chain []GateFrame

func frameOf(mf *mkFile, l listing, x *GateExpr) GateFrame {
	return GateFrame{At: mf.rel + ":" + strconv.Itoa(l.a.line), Text: l.a.text, Cond: x.String(), expr: x}
}

// objChain は mf の中で obj（"foo.o"）が作られる条件を、外側から並べて返す。部品
// （foo-y += bar.o）なら foo.o の条件を先に並べる。found は mf に obj が出てくるか。
// terminal は obj-* / lib-* に行き着いたか（行き着かなければ、条件は分からない）。
func objChain(mf *mkFile, obj string, depth int) (c chain, found bool) {
	ls := mf.listings(obj, false)
	if len(ls) == 0 {
		return nil, false
	}
	var alts []chain
	for _, l := range ls {
		switch {
		case l.prefix == "obj" || l.prefix == "lib" || l.prefix == "?":
			alts = append(alts, chain{frameOf(mf, l, l.cond)})
		case kbuildDirPrefixes[l.prefix]:
			// core-y += foo.o（一番上のビルドのファイル）
			alts = append(alts, chain{frameOf(mf, l, l.cond)})
		case l.prefix+".o" == obj:
			continue // gen-objs := gen.o（ホストのプログラム）は自分自身の部品
		default:
			// 部品: prefix.o の条件の下
			var up chain
			cond := l.cond
			if depth >= 4 {
				up = chain{frameOf(mf, l, gateUnknown("composite object nested too deep"))}
			} else if uc, ok := objChain(mf, l.prefix+".o", depth+1); ok {
				up = uc
			} else if uc, mode, ok := varListChain(mf, l.prefix, depth+1); ok {
				// 並びの変数: obj-y += $(mmu-y)。mmu-$(CONFIG_X) の X は、$(mmu-y) なら y のときだけ
				up, cond = uc, gateJoin("and", l.a.ctx, lhsCondMode(l.a.lhs, mode))
			} else {
				up = chain{frameOf(mf, l, gateUnknown(l.prefix+".o is not listed in "+mf.rel))}
			}
			alts = append(alts, append(append(chain{}, up...), frameOf(mf, l, cond)))
		}
	}
	switch len(alts) {
	case 0:
		return nil, false
	case 1:
		return alts[0], true
	}
	// 複数の行で並べている: 1 つの段にまとめ、条件を || でつなぐ
	var ors []*GateExpr
	for _, a := range alts {
		var xs []*GateExpr
		for _, f := range a {
			xs = append(xs, f.expr)
		}
		ors = append(ors, gateJoin("and", xs...))
	}
	x := gateJoin("or", ors...)
	f := alts[0][len(alts[0])-1]
	f.Cond, f.expr, f.More = x.String(), x, len(ls)-1
	return chain{f}, true
}

// varListChain は、並びの変数 prefix-y（prefix-m）を $(prefix-y) の形でほかの並びに入れて
// いるとき、その並びの条件を返す（mm/Makefile の obj-y := ... $(mmu-y)）。mode は使われた
// 変数の頭の後ろ（'y' か 'm'）。
func varListChain(mf *mkFile, prefix string, depth int) (chain, byte, bool) {
	for _, mode := range []byte{'y', 'm'} {
		for _, ref := range []string{"$(" + prefix + "-" + string(mode) + ")", "${" + prefix + "-" + string(mode) + "}"} {
			if c, ok := objChain(mf, ref, depth); ok {
				return c, mode, true
			}
		}
	}
	return nil, 0, false
}

// lhsCondMode は左辺の条件を、並びの変数の頭の後ろ（mode: y か m）で読み直す。
// prefix-$(CONFIG_X) の項目は、$(prefix-y) に入るなら CONFIG_X=y のときだけ。
func lhsCondMode(lhs string, mode byte) *GateExpr {
	_, cond, ok := lhsCond(lhs)
	if !ok {
		return gateUnknown(clipMk(lhs))
	}
	if cond.Op == "atom" {
		return gateAtom(cond.Name, mode)
	}
	m := reMkLHS.FindStringSubmatch(lhs)
	if m != nil && (m[2] == "y" || m[2] == "m") && m[2][0] != mode {
		return gateFalse // prefix-m の項目は $(prefix-y) に入らない
	}
	return cond
}

// dirChain は mf で dir（"foo/"、"foo/bar/"）を並べる段。
func dirChain(mf *mkFile, dir string, top bool) (chain, bool) {
	ls := mf.listings(dir, top)
	var ors []*GateExpr
	var first *listing
	n := 0
	for i := range ls {
		l := ls[i]
		if !kbuildDirPrefixes[l.prefix] && l.prefix != "?" {
			continue
		}
		if first == nil {
			first = &ls[i]
		}
		n++
		ors = append(ors, l.cond)
	}
	if first == nil {
		return nil, false
	}
	x := gateJoin("or", ors...)
	f := frameOf(mf, *first, x)
	f.More = n - 1
	return chain{f}, true
}

// gateOf は abs のファイルの条件を作る。
func (k *KbuildReader) gateOf(abs string, deps map[string]fileStamp) *FileGate {
	if !pathWithin(k.root, abs) {
		return nil
	}
	dir := filepath.Dir(abs)
	base := filepath.Base(abs)
	obj := strings.TrimSuffix(base, filepath.Ext(base)) + ".o"
	var inner chain
	at := ""
	mf := k.makefileIn(dir, deps)
	if mf != nil && mf.kbuild {
		if c, ok := objChain(mf, obj, 0); ok {
			inner, at = c, dir
		}
	}
	if at == "" && !k.isRoot(dir) {
		// 上のディレクトリで sub/foo.o と並べている
		parent := filepath.Dir(dir)
		if pm := k.makefileIn(parent, deps); pm != nil && pm.kbuild {
			if c, ok := objChain(pm, filepath.Base(dir)+"/"+obj, 0); ok {
				inner, at = c, parent
			}
		}
	}
	if at == "" {
		if mf == nil || !mf.kbuild {
			return nil // Kbuild のツリーではない（ファイルの条件は読まない）
		}
		// 名前が無い（ほかのファイルが #include する .c など）: ファイルの条件は分からない。
		// ディレクトリの条件は掛かる（ディレクトリが切れていれば、中のものは作られない）
		x := gateUnknown(obj + " is not listed in " + mf.rel)
		inner, at = chain{{At: mf.rel, Cond: x.String(), expr: x}}, dir
	}
	outer, stop, unread := k.dirGate(at, deps)
	g := &FileGate{Stop: stop, Unread: unread}
	for _, f := range append(outer, inner...) {
		if f.expr.Op == "true" {
			continue
		}
		g.Frames = append(g.Frames, f)
	}
	return g
}

func (k *KbuildReader) isRoot(dir string) bool {
	return SamePath(filepath.Clean(dir), filepath.Clean(k.root))
}

// dirGate はディレクトリ dir（の中のものがビルドされる）の条件を、上のディレクトリの
// ビルドのファイルから外側に向かって集め、外側から並べて返す。stop は途中で止めた理由。
func (k *KbuildReader) dirGate(dir string, deps map[string]fileStamp) (chain, string, []string) {
	var levels []chain
	var notes []string
	var missing []string // ビルドのファイルが無いディレクトリ（内側から）
	done := func() (chain, string, []string) {
		if len(missing) == 1 {
			notes = append([]string{missing[0] + " has no Makefile or Kbuild in the tree, so whether it builds its subdirectories is not checked"}, notes...)
		} else if len(missing) > 1 {
			notes = append([]string{strings.Join(missing, ", ") + " have no Makefile or Kbuild in the tree, so whether they build their subdirectories is not checked"}, notes...)
		}
		return reverseChains(levels), strings.Join(notes, "; "), missing
	}
	cur := dir
	for step := 0; step < 32 && !k.isRoot(cur); step++ {
		// 親から順に、cur を（親からの道で）並べているビルドのファイルを探す
		found := false
		anc := filepath.Dir(cur)
		for hop := 0; hop < 3; hop++ {
			rel, err := filepath.Rel(anc, cur)
			if err != nil {
				break
			}
			if am := k.makefileIn(anc, deps); am != nil && (am.kbuild || k.isRoot(anc)) {
				if c, ok := dirChain(am, filepath.ToSlash(rel)+"/", k.isRoot(anc)); ok {
					levels = append(levels, c)
					cur = anc
					found = true
					break
				}
			}
			if k.isRoot(anc) {
				break
			}
			anc = filepath.Dir(anc)
		}
		if found {
			continue
		}
		parent := filepath.Dir(cur)
		if k.isRoot(parent) {
			// 一番上のディレクトリは、一番上のビルドのファイルがいろいろな変数（アーキテクチャの
			// Makefile を含む）で並べるので、見つからなくても分からないとは言わない。
			// そのディレクトリにビルドのファイルが無いことをもう書いたなら、繰り返さない
			if n := len(missing); n == 0 || missing[n-1] != k.relDir(cur) {
				notes = append(notes, "top-level directory "+k.relDir(cur)+" is not checked")
			}
			return done()
		}
		pm := k.makefileIn(parent, deps)
		switch {
		case pm == nil:
			// 一部だけのツリー: この段は読めないが、外側の段（さらに上の obj-$(CONFIG_X) += dir/）は掛かる
			missing = append(missing, k.relDir(parent))
		case !pm.kbuild:
			notes = append(notes, k.relDir(parent)+" is not a Kbuild directory; directories above "+k.relDir(cur)+" are not checked")
			return done()
		default:
			x := gateUnknown(k.relDir(cur) + " is not listed in " + pm.rel)
			levels = append(levels, chain{{At: pm.rel, Cond: x.String(), expr: x}})
		}
		cur = parent
	}
	return done()
}

func (k *KbuildReader) relDir(dir string) string {
	rel, err := filepath.Rel(k.root, dir)
	if err != nil || rel == "." {
		return "the root"
	}
	return filepath.ToSlash(rel) + "/"
}

func reverseChains(levels []chain) chain {
	var out chain
	for i := len(levels) - 1; i >= 0; i-- {
		out = append(out, levels[i]...)
	}
	return out
}

// EvalGate はファイルの条件をこの設定で評価する。答えと、段ごとの値を返す。by は決め手
// （分からないなら、分からなかった名前か書き方）を、"CONFIG_X=1" のような形で並べる。
func (p *Profile) EvalGate(g *FileGate) (state Tri, by []string, frames []Tri) {
	if g == nil || len(g.Frames) == 0 {
		return TriTrue, nil, nil
	}
	state = TriTrue
	var falseBy, unknownBy, trueBy []string
	for _, f := range g.Frames {
		s, n := p.evalGateExpr(f.expr)
		frames = append(frames, s)
		switch s {
		case TriFalse:
			state = TriFalse
			falseBy = append(falseBy, n...)
		case TriUnknown:
			if state != TriFalse {
				state = TriUnknown
			}
			unknownBy = append(unknownBy, n...)
		default:
			trueBy = append(trueBy, n...)
		}
	}
	switch state {
	case TriFalse:
		by = falseBy
	case TriUnknown:
		by = unknownBy
	default:
		by = trueBy
	}
	return state, uniqSorted(by), frames
}

func uniqSorted(xs []string) []string {
	if len(xs) == 0 {
		return nil
	}
	sort.Strings(xs)
	out := xs[:1]
	for _, x := range xs[1:] {
		if x != out[len(out)-1] {
			out = append(out, x)
		}
	}
	return out
}

// evalGateExpr は 3 つの値で式を評価する。名前は Describe の形。
func (p *Profile) evalGateExpr(x *GateExpr) (Tri, []string) {
	switch x.Op {
	case "true":
		return TriTrue, nil
	case "false":
		return TriFalse, nil
	case "unknown":
		return TriUnknown, []string{x.Why}
	case "atom":
		return p.evalKconfig(x.Name, x.Mode)
	case "not":
		s, n := p.evalGateExpr(x.Args[0])
		return -s, n
	}
	// and / or: 決め手の値（and なら偽、or なら真）が 1 つでもあれば決まる
	decide := TriFalse
	if x.Op == "or" {
		decide = TriTrue
	}
	var dec, unk, all []string
	sawUnknown, sawDecide := false, false
	for _, a := range x.Args {
		s, n := p.evalGateExpr(a)
		all = append(all, n...)
		switch s {
		case decide:
			sawDecide = true
			dec = append(dec, n...)
		case TriUnknown:
			sawUnknown = true
			unk = append(unk, n...)
		}
	}
	switch {
	case sawDecide:
		return decide, dec
	case sawUnknown:
		return TriUnknown, unk
	}
	return -decide, all
}

// evalKconfig は CONFIG_X が y か m か（mode）を、設定で評価する。.config の y は CONFIG_X、
// m は CONFIG_X_MODULE が定義される。--undef CONFIG_X だけを渡されたら（CONFIG_X_MODULE を
// 言っていなければ）、その設定は切れているとみなす。
func (p *Profile) evalKconfig(name string, mode byte) (Tri, []string) {
	ys, _, _ := p.Lookup(name)
	ms, _, _ := p.Lookup(name + "_MODULE")
	dy := []string{p.Describe(name)}
	dm := []string{p.Describe(name + "_MODULE")}
	isY, isM := TriUnknown, TriUnknown
	switch {
	case ys == 1:
		isY = TriTrue
	case ys == -1:
		isY = TriFalse
	case ms == 1:
		isY = TriFalse
	}
	switch {
	case ms == 1:
		isM = TriTrue
	case ms == -1:
		isM = TriFalse
	case ys != 0:
		isM = TriFalse // CONFIG_X が決まっていて、_MODULE は言っていない
	}
	switch mode {
	case 'y':
		if isY == TriFalse && ms == 1 {
			return TriFalse, dm
		}
		return isY, dy
	case 'm':
		if ms == 0 {
			return isM, dy // CONFIG_X で決めた（決まらなければ CONFIG_X が無い）
		}
		return isM, dm
	}
	switch {
	case isY == TriTrue:
		return TriTrue, dy
	case isM == TriTrue:
		return TriTrue, dm
	case isY == TriFalse && isM == TriFalse:
		if ms == 0 {
			return TriFalse, dy
		}
		return TriFalse, append(dy, dm...)
	}
	return TriUnknown, dy
}

// kbuildReaders はルートごとの KbuildReader。
var kbuildReaders sync.Map

// KbuildFor は root のツリーの KbuildReader（ルートごとに 1 つ）。
func KbuildFor(root string) *KbuildReader {
	if v, ok := kbuildReaders.Load(root); ok {
		return v.(*KbuildReader)
	}
	v, _ := kbuildReaders.LoadOrStore(root, NewKbuildReader(root))
	return v.(*KbuildReader)
}
