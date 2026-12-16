package engine

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 関数の外の関数ポインタの変数（postgres の `ExecutorRun_hook`）。プラグインが関数を入れ、
// 本体は `(*hook)(...)` か `hook(...)` で呼ぶ。メンバーではないので表からは引けない。
// その変数を呼ぶ所と、その変数に関数を入れている所をツリー全体から探す。
// varKinds は索引で変数を表す種類。
var varKinds = map[string]bool{"var": true, "variable": true, "externvar": true, "extern": true}

// isPtrVar は name の定義が索引に変数としてだけある（関数もマクロも無い）か。
// 呼び出しの形（`(*name)(...)`、`name(...)`）と合わせて、関数ポインタの変数とみなす。
func (e *Engine) isPtrVar(ctx context.Context, name string) bool {
	hits := e.indexDefs(ctx, name)
	if len(hits) == 0 {
		return false
	}
	for _, h := range hits {
		if !varKinds[h.Kind] {
			return false
		}
	}
	return true
}

// reDerefCall は `(*hook)(...)` の古い呼び方の変数の名前。
var reDerefCall = regexp.MustCompile(`\(\s*\*\s*([A-Za-z_]\w*)\s*\)\s*\(`)

// ptrVarCallRe は変数 name を呼んでいる形（`name(`、`(*name)(`）。メンバー（`->name(`）は除く。
func ptrVarCallRe(name string) *regexp.Regexp {
	q := regexp.QuoteMeta(name)
	return regexp.MustCompile(`(?:^|[^\w.>*])` + q + subsPat + `\s*\(|\(\s*\*\s*` + q + subsPat + `\s*\)\s*\(`)
}

// ptrVarCallSites は関数の外の関数ポインタの変数 name を呼んでいる所を、関数ごとに返す。
func (e *Engine) ptrVarCallSites(ctx context.Context, name, dir, glob string) ([]search.CallSite, bool) {
	scope, err := e.Dir(dir)
	if err != nil {
		return nil, false
	}
	refs, _, truncated, err := search.FindRefSites(ctx, search.RefQuery{Word: name, Root: e.Root, Scope: scope, Glob: glob, Limit: 1000})
	if err != nil {
		return nil, false
	}
	re := ptrVarCallRe(name)
	var out []search.CallSite
	for _, r := range refs {
		lines, err := search.CachedLines(r.File)
		if err != nil || r.CallLine < 1 || r.CallLine > len(lines) {
			continue
		}
		code := search.CodeLines(lines)
		if !re.MatchString(code[r.CallLine-1]) {
			continue
		}
		sc := scopeAt(r.File, r.CallLine)
		if sc.start == 0 || sc.isLocal(name) {
			continue
		}
		fn := ""
		for _, fr := range search.CachedFunctionRanges(r.File) {
			if fr.Start <= r.CallLine && r.CallLine <= fr.End {
				fn = fr.Name
			}
		}
		if fn == "" {
			continue
		}
		out = append(out, search.CallSite{Func: fn, File: r.File, Line: sc.start, CallLine: r.CallLine, Indirect: true, Text: strings.TrimSpace(r.Text)})
	}
	return out, truncated
}

// ptrVarTargets は関数の外の関数ポインタの変数 name に入れている関数を、ツリー全体の
// 代入（`name = f;`、`T name = f;`、`name = &f;`）から集める。別の変数からのコピー
// （`name = prev_hook;`）は関数ではないので入れない。from は呼ぶ側のファイル（空なら見ない）で、
// そこに同じ名前の static があれば、そのファイルの中だけを見る。
func (e *Engine) ptrVarTargets(ctx context.Context, name, scope, from string, defs bool) ([]Target, bool, error) {
	sites, _, truncated, err := search.FindRefSites(ctx, search.RefQuery{
		Word: name, Root: e.Root, Scope: scope, AssignOnly: true, Limit: targetsSiteLimit,
	})
	if err != nil {
		return nil, false, err
	}
	own := e.staticVarFile(ctx, name, from)
	re := regexp.MustCompile(`(?:^|[^\w.>])` + regexp.QuoteMeta(name) + `\s*=\s*(?:\([^()]*\)\s*)?&?\s*([A-Za-z_]\w*)\s*(?:[,;)]|$)`)
	byName := map[string]*Target{}
	var order []string
	for _, s := range sites {
		if own != "" && !exactFile(s.File, own) {
			continue
		}
		m := re.FindStringSubmatch(s.Text)
		if m == nil {
			continue
		}
		fn := m[1]
		if fn == "NULL" || fn == "nullptr" || fn == "0" || fn == name {
			continue
		}
		param := !s.Table && s.Func != "" && isParamOf(s, fn)
		if !param && e.isPtrVar(ctx, fn) {
			continue
		}
		t := byName[fn]
		if t == nil {
			t = &Target{Func: fn}
			byName[fn] = t
			order = append(order, fn)
		}
		if param && t.ParamOf == "" {
			t.ParamOf = s.Func
		}
		t.Places++
		if len(t.At) < 3 {
			t.At = append(t.At, SetAt{File: e.Rel(s.File), Line: s.CallLine})
		}
	}
	// 配列なら、中身は初期化子の並びと要素への代入
	stores, cut, err := e.arrayStores(ctx, name, scope, false)
	if err != nil {
		return nil, false, err
	}
	truncated = truncated || cut
	for _, st := range stores {
		if own != "" && !exactFile(st.site.File, own) {
			continue
		}
		param := !st.site.Table && st.site.Func != "" && isParamOf(st.site, st.fn)
		if !param && e.isPtrVar(ctx, st.fn) {
			continue
		}
		t := byName[st.fn]
		if t == nil {
			t = &Target{Func: st.fn}
			byName[st.fn] = t
			order = append(order, st.fn)
		}
		if param && t.ParamOf == "" {
			t.ParamOf = st.site.Func
		}
		t.Places++
		if len(t.At) < 3 {
			t.At = append(t.At, SetAt{File: st.at.File, Line: st.at.Line})
		}
	}
	out := make([]Target, 0, len(order))
	for _, fn := range order {
		t := byName[fn]
		if defs && t.ParamOf == "" {
			for _, h := range e.indexDefs(ctx, fn) {
				if h.Kind == "func" {
					t.Def = &Loc{File: e.Rel(h.File), Line: h.Line}
					break
				}
			}
		}
		out = append(out, *t)
	}
	return out, truncated, nil
}

// ptrVarCallAt は file の line 行で、関数の外の関数ポインタの変数を呼んでいれば、その名前を返す
// （`(*hook)(x)`、`hook(x)`）。want を渡すとその名前だけを見る。
func (e *Engine) ptrVarCallAt(ctx context.Context, absFile string, line int, want string) string {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	l := search.CodeLines(lines)[line-1]
	var names []string
	for _, m := range reDerefCall.FindAllStringSubmatch(l, -1) {
		names = append(names, m[1])
	}
	if hits, _, err := search.FindCalleesInRange(absFile, line, line, ""); err == nil {
		for _, h := range hits {
			if h.Subscript && !h.Indirect {
				names = append(names, h.Name)
			}
		}
	}
	for _, loc := range reCallName.FindAllStringSubmatchIndex(l, -1) {
		if loc[2] > 0 && strings.ContainsAny(l[loc[2]-1:loc[2]], ".>") {
			continue // メンバー（`p->hook(`）は表の側で答える
		}
		names = append(names, l[loc[2]:loc[3]])
	}
	sc := scopeAt(absFile, line)
	for _, n := range names {
		if (want != "" && n != want) || cKeyword[n] || sc.isLocal(n) {
			continue
		}
		if e.isPtrVar(ctx, n) {
			return n
		}
	}
	return ""
}

// ptrVarTargetsResult は関数ポインタの変数 name の行き先を targets の答えの形にする。
func (e *Engine) ptrVarTargetsResult(ctx context.Context, name string, o TargetsOptions, call *Loc) (TargetsResult, error) {
	res := TargetsResult{Member: name, Pointer: true, Call: call, Targets: []Target{}}
	scope, err := e.Dir(o.Dir)
	if err != nil {
		return res, err
	}
	from := ""
	if call != nil {
		from = e.Abs(call.File)
	}
	ts, truncated, err := e.ptrVarTargets(ctx, name, scope, from, !o.noDefs)
	if err != nil {
		return res, err
	}
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].Func < ts[j].Func })
	if !o.noDefs {
		e.noteTargets(ctx, ts)
	}
	res.Targets, res.Truncated = ts, truncated
	if len(ts) == 0 {
		res.Hint = "nothing in the tree assigns a function to " + name + " by name; it may be set from outside the tree (a plugin) or copied from another pointer: `refs " + name + "` lists its uses"
	}
	return res, nil
}
