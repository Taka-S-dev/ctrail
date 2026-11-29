package engine

import (
	"context"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/model"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 呼び出しや参照の行が #if の中にあると、その呼び出しはある設定のときにしか存在しない。
// 一覧の行にその条件を添えて、エージェントが「いつも呼ばれる」と読み違えないようにする。
// 条件は評価しない（ビルドの設定を知らない）。ただし、ツリーのどこでも定義されない
// フラグ（#define も、ビルドのファイルの -D も、Kconfig の config も無い）は、
// 「どこでも設定されない」と添える。たぶん切れている、の手がかりになる。

// condAt は file の line 行を囲む #if の条件を、外側から短い形で返す。インクルード
// ガード（`#ifndef X_H` の次の行が `#define X_H`）は外す。
func condAt(absFile string, line int) []string {
	stack, err := search.ExtractIfdefStack(absFile, line)
	if err != nil || len(stack) == 0 {
		return nil
	}
	lines, _ := search.CachedLines(absFile)
	var out []string
	for _, f := range stack {
		if isIncludeGuard(lines, f) {
			continue
		}
		if l := condLabel(f); l != "" {
			out = append(out, l)
		}
	}
	return out
}

var reDefineName = regexp.MustCompile(`^#\s*define\s+([A-Za-z_]\w*)`)

func isIncludeGuard(lines []string, f model.IfdefFrame) bool {
	name := strings.TrimSpace(f.Condition)
	switch f.Directive {
	case "ifndef":
	case "if":
		m := regexp.MustCompile(`^!\s*defined\s*\(?\s*([A-Za-z_]\w*)\s*\)?$`).FindStringSubmatch(name)
		if m == nil {
			return false
		}
		name = m[1]
	default:
		return false
	}
	for i := f.Line; i < len(lines) && i < f.Line+3; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		m := reDefineName.FindStringSubmatch(t)
		return m != nil && m[1] == name
	}
	return false
}

func condLabel(f model.IfdefFrame) string {
	c := strings.Join(strings.Fields(f.Condition), " ")
	switch f.Directive {
	case "ifdef":
		return c
	case "ifndef":
		return "!" + c
	case "if":
		return c
	case "elif":
		return "elif " + c
	case "else":
		return "else of " + c
	}
	return c
}

// reFlag は条件の中のフラグの名前（defined(X)、#ifdef X、X == 1 の X）。
var reFlag = regexp.MustCompile(`[A-Za-z_]\w*`)

// condFlags は条件の並びに出てくるフラグの名前を返す（defined などの語と、
// コンパイラやプラットフォームが決めるもの（__GNUC__、_WIN32 など）は除く）。
func condFlags(conds []string) []string {
	var out []string
	for _, c := range conds {
		for _, loc := range reFlag.FindAllStringIndex(c, -1) {
			// 数の一部（0x10100000L の x10100000L、10UL の UL）は名前ではない
			if loc[0] > 0 && c[loc[0]-1] >= '0' && c[loc[0]-1] <= '9' {
				continue
			}
			w := c[loc[0]:loc[1]]
			switch w {
			case "defined", "elif", "else", "of":
				continue
			}
			if strings.HasPrefix(w, "__") || strings.HasPrefix(w, "_WIN") || strings.HasPrefix(w, "_M_") ||
				strings.HasPrefix(w, "_MSC") || w == "_POSIX_C_SOURCE" || w == "_GNU_SOURCE" {
				continue
			}
			out = append(out, w)
		}
	}
	return out
}

// reBuildWord はビルドのファイルの中の名前（-DX の X も）。
var reBuildWord = regexp.MustCompile(`(?:-D)?([A-Za-z_]\w*)`)

// buildFileGlobs はビルドの設定が書かれるファイル。-D や option() や config を探す。
var buildFileGlobs = "Makefile*,makefile*,GNUmakefile,*.mk,*.mak,CMakeLists.txt,*.cmake,Kconfig*,configure.ac,configure.in,*.am,*.pro,*.pri,*.vcxproj,*.props,*.gn,*.gni,*.bazel,BUILD,meson.build,*.inf,*.conf"

const unsetFlagLimit = 60

// unsetFlags は flags のうち、ツリーのどこにも設定する所が見つからないものを返す。
// 探すのは、#define（ctags のマクロ表）と、ビルドのファイルの中の名前
// （-DX、option(X ...)、config X、AC_DEFINE(X ...) など、名前が出ていればよい）。
// Linux の CONFIG_X は Kconfig では config X と書くので、CONFIG_ を外した名前も探す。
func (e *Engine) unsetFlags(ctx context.Context, flags []string) map[string]bool {
	uniq := map[string]bool{}
	for _, f := range flags {
		uniq[f] = true
	}
	if len(uniq) == 0 || len(uniq) > unsetFlagLimit {
		return nil
	}
	defined := map[string]bool{}
	macros := search.CtagsMacroWait(e.Root, macroWaitBudget)
	if !macros.Ready {
		return nil // 表が読めないなら「どこにも無い」とは言えない
	}
	names := macros.Symbols.Macros
	var rest []string
	for f := range uniq {
		if i := sort.SearchStrings(names, f); i < len(names) && names[i] == f {
			defined[f] = true
			continue
		}
		rest = append(rest, f)
	}
	if len(rest) > 0 {
		var alts []string
		for _, f := range rest {
			alts = append(alts, regexp.QuoteMeta(f))
			if k := strings.TrimPrefix(f, "CONFIG_"); k != f && k != "" {
				alts = append(alts, regexp.QuoteMeta(k))
			}
		}
		ms, err := search.Search(ctx, search.Options{
			// -DX は D と X の間に語の切れ目が無いので、-D の後ろも探す
			Pattern: `(?:-D|\b)(` + strings.Join(alts, "|") + `)\b`, Dir: e.Root, Regex: true, CaseSensitive: true,
			FileGlob: buildFileGlobs, ContextLines: -1, MaxPerFile: 2000,
		})
		if err != nil {
			return nil
		}
		for _, m := range ms {
			kconfig := strings.Contains(filepath.Base(m.File), "Kconfig")
			for _, g := range reBuildWord.FindAllStringSubmatch(m.Text, -1) {
				w := g[1]
				if uniq[w] {
					defined[w] = true
				}
				if kconfig && uniq["CONFIG_"+w] {
					defined["CONFIG_"+w] = true
				}
			}
		}
	}
	out := map[string]bool{}
	for f := range uniq {
		if !defined[f] {
			out[f] = true
		}
	}
	return out
}

// Cond は一覧の行に付ける #if の条件。
type Cond struct {
	If []string `json:"if,omitempty"` // 外側から
	// Unset はその中で、ツリーのどこでも定義されないフラグ。生成されるヘッダーや
	// ビルドのコマンドで渡されることはあるので、断定ではない
	Unset []string `json:"unset,omitempty"`
	// Likely は、どの条件も単純な形（X、!X、defined(X)、!defined(X)）で、決め手が
	// 定義されないフラグだけのときの見込み。"off" はたぶんこの行はコンパイルされない、
	// "on" はたぶんされる。決められなければ空。ビルドの設定があるときは付けない
	// （設定に無い名前を偽とみなすことになる）
	Likely string `json:"likely,omitempty"`
	// Built はビルドの設定で評価した答え（設定があるときだけ）。"yes" はコンパイルされる、
	// "no" は設定では切れている、"unknown" は設定に無い名前で決まらない
	Built string `json:"built,omitempty"`
	// By は Built の決め手の名前と設定での値（unknown なら、設定に無い名前）
	By []string `json:"by,omitempty"`
}

var reSimpleCond = regexp.MustCompile(`^(!?)\s*(?:defined\s*\(\s*([A-Za-z_]\w*)\s*\)|defined\s+([A-Za-z_]\w*)|([A-Za-z_]\w*))$`)

// likely は条件の並びの見込みを返す。定義されないフラグは偽とみなす。
func likely(conds []string, unset map[string]bool) string {
	all := true
	for _, c := range conds {
		m := reSimpleCond.FindStringSubmatch(strings.TrimSpace(c))
		if m == nil {
			all = false
			continue
		}
		name := m[2] + m[3] + m[4]
		if !unset[name] {
			all = false // 定義されているフラグ。この設定で有効かは分からない
			continue
		}
		val := m[1] == "!" // 定義されないなら X は偽、!X は真
		if !val {
			return "off"
		}
	}
	if all {
		return "on"
	}
	return ""
}

// condNotes は (file, line) の並びに #if の条件を付ける。フラグがどこかで設定されて
// いるかは、まとめて 1 回だけ調べる。
func (e *Engine) condNotes(ctx context.Context, locs []Loc) []*Cond {
	out := make([]*Cond, len(locs))
	var flags []string
	p := e.ActiveProfile(ctx)
	for i, l := range locs {
		if l.File == "" || l.Line < 1 {
			continue
		}
		abs := e.Abs(l.File)
		if c := condAt(abs, l.Line); len(c) > 0 {
			out[i] = &Cond{If: c}
			flags = append(flags, condFlags(c)...)
		}
		if p == nil {
			continue
		}
		// どの #if にも入らない行は、設定に依らずコンパイルされるので何も添えない
		if le, err := p.EvalLine(abs, l.Line); err == nil && (out[i] != nil || le.State != search.TriTrue) {
			if out[i] == nil {
				out[i] = &Cond{}
			}
			out[i].Built, out[i].By = builtNote(p, le)
		}
	}
	unset := e.unsetFlags(ctx, flags)
	if len(unset) > 0 {
		for _, c := range out {
			if c == nil {
				continue
			}
			for _, f := range condFlags(c.If) {
				if unset[f] {
					c.Unset = append(c.Unset, f)
				}
			}
			if p == nil {
				c.Likely = likely(c.If, unset)
			}
		}
	}
	return out
}

// noteCallers は呼び出し元の木の各行（呼び出しの行）に条件を付ける。
func (e *Engine) noteCallers(ctx context.Context, ns []CallerNode) {
	var ptrs []*CallerNode
	var walk func([]CallerNode)
	walk = func(xs []CallerNode) {
		for i := range xs {
			ptrs = append(ptrs, &xs[i])
			walk(xs[i].Callers)
		}
	}
	walk(ns)
	locs := make([]Loc, len(ptrs))
	for i, p := range ptrs {
		locs[i] = Loc{File: p.File, Line: p.CallLine}
	}
	var g guardCache
	for i, c := range e.condNotes(ctx, locs) {
		ptrs[i].Cond = c
		if ptrs[i].Func != "" {
			ptrs[i].When = g.at(e.Abs(ptrs[i].File), ptrs[i].CallLine)
			for k := range ptrs[i].MoreCalls {
				m := &ptrs[i].MoreCalls[k]
				m.When = g.at(e.Abs(ptrs[i].File), m.CallLine)
			}
		}
	}
}

// noteCallees は呼び出し先の木の各行に条件を付ける。呼び出しの行は、上の段の関数の
// ファイルにある（1 段目は file）。
func (e *Engine) noteCallees(ctx context.Context, file string, cs []Callee) {
	type at struct {
		c    *Callee
		file string
	}
	var all []at
	var walk func(string, []Callee)
	walk = func(f string, xs []Callee) {
		for i := range xs {
			all = append(all, at{&xs[i], f})
			if xs[i].Def != nil {
				walk(xs[i].Def.File, xs[i].Children)
			}
		}
	}
	walk(file, cs)
	locs := make([]Loc, len(all))
	for i, a := range all {
		locs[i] = Loc{File: a.file, Line: a.c.CallLine}
	}
	var g guardCache
	for i, c := range e.condNotes(ctx, locs) {
		all[i].c.Cond = c
		all[i].c.When = g.at(e.Abs(all[i].file), all[i].c.CallLine)
	}
}

// notePath は経路の各段（次の関数を呼んでいる行）に条件を付ける。
func (e *Engine) notePath(ctx context.Context, r PathResult) PathResult {
	locs := make([]Loc, len(r.Path))
	for i, s := range r.Path {
		locs[i] = Loc{File: s.File, Line: s.CallLine}
	}
	for i, c := range e.condNotes(ctx, locs) {
		r.Path[i].Cond = c
	}
	return r
}

// noteImpact は影響の各行（呼び出し・使用の行）に条件を付ける。
func (e *Engine) noteImpact(ctx context.Context, r *ImpactResult) {
	var ptrs []*ImpactFunc
	for li := range r.Levels {
		for fi := range r.Levels[li].Funcs {
			ptrs = append(ptrs, &r.Levels[li].Funcs[fi])
		}
	}
	locs := make([]Loc, len(ptrs))
	for i, p := range ptrs {
		locs[i] = Loc{File: p.File, Line: p.CallLine}
	}
	for i, c := range e.condNotes(ctx, locs) {
		ptrs[i].Cond = c
	}
}

// noteRefs は参照の各行に条件を付ける。
func (e *Engine) noteRefs(ctx context.Context, refs []Ref) {
	locs := make([]Loc, len(refs))
	for i, r := range refs {
		locs[i] = Loc{File: r.File, Line: r.Line}
	}
	var g guardCache
	for i, c := range e.condNotes(ctx, locs) {
		refs[i].Cond = c
		if refs[i].Func != "" {
			refs[i].When = g.at(e.Abs(refs[i].File), refs[i].Line)
		}
	}
}
