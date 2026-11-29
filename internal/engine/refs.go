package engine

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// RefOptions は参照の探し方。
type RefOptions struct {
	Word   string
	Dir    string
	Limit  int
	Assign bool   // その語へ書き込んでいる行だけ
	Read   bool   // その語を読んでいる行だけ（Assign の裏返し。x++ は読み書き、&x はアドレス）
	Filter string // 空白区切りで AND、先頭 - で除外、path: / file: でパスだけに当てる
	Group  string // "value" / "func" / "file"、または "value,func" のように2段
	Sample int    // Group のときに各まとまりへ付ける位置の数
	// Type を渡すと、その struct（typedef 名でもよい）のメンバーとしての参照だけを残す
	Type string
	// Global は、同じ名前のメンバー（`->name` / `.name`）を除いて、変数としての使用だけを残す
	Global bool
	// Receiver を渡すと、メンバーとしての使用のうち、受け手の式がそれに合うものだけを残す
	// （`MyProc` なら `MyProc->lwWaiting`。末尾の * は前方一致）
	Receiver string
}

const errReceiverGlobal = "--global keeps the variable, --receiver keeps member uses through one expression; pass one"

// refFilteredFetch は、取ってきた後で絞る（--type / --global）ときに引く件数。
// 絞った後の件数をそのまま「全部で何件」と言えるよう、まとめて数える（--group）のと
// 同じ予算にする。
const refFilteredFetch = 20000

// Ref は参照の1件。
type Ref struct {
	File string   `json:"file"`
	Line int      `json:"line"`
	Text string   `json:"text"`
	Func string   `json:"func,omitempty"`
	Cond *Cond    `json:"cond,omitempty"` // 行を囲む #if
	When []string `json:"when,omitempty"` // 行が実行される条件（if / else / case / 前の早い return）
	// As は、名前がメンバーとしても変数としても定義されているときの、この行での使い方
	// （"member" / "var" / "member,var"）
	As string `json:"as,omitempty"`
	// Access は --read のときの、この行での名前の使われ方（"read" / "write" / "addr" の
	// カンマ区切り。`x++` は "read,write"）
	Access string `json:"access,omitempty"`
}

type RefResult struct {
	Word string `json:"word"`
	Refs []Ref  `json:"refs"`
	// Struct は --type で絞った struct、Unsure は受け手の型を辿れずに外した数
	Struct string `json:"struct,omitempty"`
	Unsure int    `json:"unsure,omitempty"`
	// Receiver は --receiver で絞った受け手の式
	Receiver string `json:"receiver,omitempty"`
	// Total は上限で切る前の件数（分かったときだけ。打ち切っていなければ len(Refs)）
	Total     int    `json:"total,omitempty"`
	Global    bool   `json:"global,omitempty"`
	Read      bool   `json:"read,omitempty"` // --read で読んでいる行だけに絞った
	Engine    string `json:"engine,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Hint      string `json:"hint,omitempty"`
	// CompiledOut はビルドの設定で切れているとして落とした参照の数（only-built）
	CompiledOut int `json:"compiled_out,omitempty"`
}

type RefGroupResult struct {
	Word      string            `json:"word"`
	Struct    string            `json:"struct,omitempty"`   // --type で絞った struct
	Global    bool              `json:"global,omitempty"`   // --global で変数としての使用だけに絞った
	Read      bool              `json:"read,omitempty"`     // --read で読んでいる行だけに絞った
	Receiver  string            `json:"receiver,omitempty"` // --receiver で絞った受け手の式
	Group     []string          `json:"group"`
	Groups    []search.RefGroup `json:"groups"`
	Total     int               `json:"total"`
	Truncated bool              `json:"truncated,omitempty"`
}

// References は語が使われている所（呼び出しに限らない）。構造体のメンバー・
// グローバル変数・マクロ・enum の値は呼び出し元の検索では見えないので、こちらで追う。
// コメントと文字列の中だけの出現、#if 0 の中は除く。
func (e *Engine) References(ctx context.Context, o RefOptions) (RefResult, error) {
	res := RefResult{Word: o.Word, Refs: []Ref{}}
	if o.Word == "" {
		return res, errors.New("word is required")
	}
	scopeNote := ""
	if o.Word, scopeNote = refsName(o.Word); o.Word == "" {
		return res, errors.New(scopeNote)
	}
	dir, err := e.Dir(o.Dir)
	if err != nil {
		res.Hint = err.Error()
		return res, nil
	}
	if o.Global && o.Type != "" {
		return res, errors.New("--global keeps the variable, --type keeps a struct member; pass one")
	}
	if o.Assign && o.Read {
		return res, errors.New("--assign keeps writes, --read keeps reads; pass one")
	}
	mode := o.mode()
	if o.Global && o.Receiver != "" {
		return res, errors.New(errReceiverGlobal)
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 100
	}
	fetch := limit
	owner := ""
	if o.Type != "" {
		owner = o.Type
		if ow, _, ok := search.StructMembers(e.Root, o.Type); ok {
			owner = ow
		}
	}
	onlyBuilt := e.onlyBuilt(ctx)
	if owner != "" || o.Global || o.Receiver != "" || onlyBuilt {
		// 型・使い方・受け手・ビルドの設定で絞るのは取ってきた後なので、多めに取る
		fetch = refFilteredFetch
	}
	total := -1
	// 索引はルートで引き、範囲で絞る。範囲をルートとして渡すと、その下には索引が
	// 無いので ripgrep に落ちていた（linux の `refs module_init --dir drivers`）
	refs, truncated, engine, err := search.FindReferencesIn(ctx, search.RefQuery{
		Word: o.Word, Root: e.Root, Scope: dir, Limit: fetch, AssignOnly: o.Assign, ReadOnly: o.Read, Filter: o.Filter, Total: &total})
	if err != nil {
		return res, err
	}
	uses := e.newNameUses(o.Word)
	if owner != "" || o.Global || o.Receiver != "" || onlyBuilt {
		if o.Receiver != "" {
			refs = e.keepReceiver(refs, o.Word, newReceiverMatcher(o.Receiver))
			res.Receiver = o.Receiver
		}
		switch {
		case owner != "":
			var unsure int
			refs, unsure = e.filterRefsByType(refs, o.Word, owner, mode)
			res.Struct, res.Unsure = owner, unsure
		case o.Global:
			refs = e.keepVariable(refs, uses, mode)
			res.Global = true
		}
		if onlyBuilt {
			kept := refs[:0:0]
			for _, r := range refs {
				if e.compiledOut(ctx, r.File, r.Line) {
					res.CompiledOut++
					continue
				}
				kept = append(kept, r)
			}
			refs = kept
		}
		// 取ってきた分を全部見てから絞ったので、打ち切っていなければ件数は正確
		total = -1
		if !truncated {
			total = len(refs)
		}
		if len(refs) > limit {
			refs, truncated = refs[:limit], true
		}
	}
	for _, r := range refs {
		res.Refs = append(res.Refs, Ref{File: e.Rel(r.File), Line: r.Line, Text: strings.TrimSpace(r.Text), Func: r.Func})
	}
	e.noteRefs(ctx, res.Refs)
	e.noteUses(ctx, res.Refs, uses, mode)
	if o.Read {
		res.Read = true
		e.noteAccess(res.Refs, o.Word, owner != "" || o.Receiver != "", o.Global)
	}
	res.Engine = engine
	res.Truncated = truncated
	if total > len(res.Refs) {
		res.Total = total
	}
	if truncated {
		shown := "this is a sample, not every reference"
		if res.Total > 0 {
			shown = "showing " + strconv.Itoa(len(res.Refs)) + " of " + strconv.Itoa(res.Total)
		}
		res.Hint = "capped: " + shown + "; narrow with --filter, --assign, --read or --dir (they apply before the cap), or use --group"
	}
	if scopeNote != "" {
		res.Hint = joinWhy(scopeNote, res.Hint)
	}
	return res, nil
}

// refsName は refs に渡された C++ の修飾名（`ns::counter`、`Class::member`）を、文字で探す
// 最後の名前にする。参照は名前で探すので囲みは確かめない。そのことを note で言う。
// 名前として読めなければ空と、その理由。
func refsName(word string) (name, note string) {
	if !strings.Contains(word, "::") {
		return word, ""
	}
	q, ok := parseScoped(word)
	if !ok {
		return "", "not an identifier: " + word + " (qualified names take identifiers joined by ::)"
	}
	return q.name, word + " was searched as " + q.name + "; references are matched by that name, the scope " + q.scopeText() + " is not checked"
}

// mode は参照のうちどの出現を見るか。
func (o RefOptions) mode() useMode {
	switch {
	case o.Assign:
		return useWrite
	case o.Read:
		return useRead
	}
	return useAny
}

// noteAccess は行ごとに名前の使われ方（読み・書き・アドレス）を付ける。判定は
// コメント・文字列を落とした行で行う。member なら struct のメンバーとしての出現
// （--type）、variable なら裸の名前の出現（--global）だけで決める。`count = p->count` を
// --type で引いたとき、左のローカルへの書き込みを「書きもする」と言わないため。
func (e *Engine) noteAccess(refs []Ref, word string, member, variable bool) {
	for i := range refs {
		text := e.codeLine(e.Abs(refs[i].File), refs[i].Line, refs[i].Text)
		var picked []search.Access
		for _, a := range search.Accesses(text, word) {
			if (member && !a.Member) || (variable && a.Member) {
				continue
			}
			picked = append(picked, a)
		}
		refs[i].Access = search.AccessLabel(picked)
	}
}

// GroupReferences は参照を1件ずつではなく、まとめて数える。上限で切る前に
// 全件を数えるので、参照が多い語でも分布が正しい。
func (e *Engine) GroupReferences(ctx context.Context, o RefOptions) (RefGroupResult, error) {
	res := RefGroupResult{Word: o.Word}
	if o.Word == "" {
		return res, errors.New("word is required")
	}
	w, note := refsName(o.Word)
	if w == "" {
		return res, errors.New(note)
	}
	o.Word = w
	levels := strings.Split(o.Group, ",")
	if len(levels) > 2 {
		return res, errors.New("group takes at most two levels, e.g. value,func")
	}
	for i, l := range levels {
		levels[i] = strings.TrimSpace(l)
		switch levels[i] {
		case "value", "func", "file":
		default:
			return res, errors.New("group must be value, func or file")
		}
	}
	dir, err := e.Dir(o.Dir)
	if err != nil {
		return res, err
	}
	sample := o.Sample
	if sample < 0 {
		sample = 0
	} else if sample > 2 {
		sample = 2
	}
	if o.Global && o.Type != "" {
		return res, errors.New("--global keeps the variable, --type keeps a struct member; pass one")
	}
	if o.Assign && o.Read {
		return res, errors.New("--assign keeps writes, --read keeps reads; pass one")
	}
	if o.Read && levels[0] == "value" {
		return res, errors.New("group=value counts assigned values; with --read group by func or file")
	}
	// 値でまとめるときは代入だけが対象（GroupRefSites が絞る）。型・使い方の判定も、
	// 書き込まれている出現で行う
	mode := o.mode()
	if levels[0] == "value" {
		mode = useWrite
	}
	var keep func(search.CallSite) bool
	if o.Receiver != "" && o.Global {
		return res, errors.New(errReceiverGlobal)
	}
	if o.Type != "" {
		owner := o.Type
		if ow, _, ok := search.StructMembers(e.Root, o.Type); ok {
			owner = ow
		}
		res.Struct = owner
		keep = func(s search.CallSite) bool {
			return e.refOfType(s.File, s.CallLine, s.Text, o.Word, owner, mode) == typeMatch
		}
	} else if o.Global {
		uses := e.newNameUses(o.Word)
		res.Global = true
		keep = func(s search.CallSite) bool {
			_, v := uses.at(s.File, s.CallLine, s.Text, mode)
			return v
		}
	}
	if o.Receiver != "" {
		m := newReceiverMatcher(o.Receiver)
		res.Receiver = o.Receiver
		inner := keep
		keep = func(s search.CallSite) bool {
			if inner != nil && !inner(s) {
				return false
			}
			for _, r := range receiversOf(e.codeLine(s.File, s.CallLine, s.Text), o.Word) {
				if m.match(r) {
					return true
				}
			}
			return false
		}
	}
	groups, total, truncated, err := search.GroupRefSites(ctx, search.RefQuery{
		// 範囲は Scope で絞り、パスは root からの相対で返す
		Word: o.Word, Root: e.Root, Scope: dir, Filter: o.Filter, AssignOnly: o.Assign, ReadOnly: o.Read, Keep: keep,
	}, levels, sample)
	if err != nil {
		return res, err
	}
	if groups == nil {
		groups = []search.RefGroup{}
	}
	res.Group, res.Groups, res.Total, res.Truncated = levels, groups, total, truncated
	res.Read = o.Read
	return res, nil
}

// noteTransitions は遷移ごとに、代入の行が実行される条件を付ける。遷移元を決めた条件
// （状態の変数そのものを見る if と、遷移元の case のラベル）は from に出ているので外す。
func noteTransitions(trs []search.StateTransition, varName string) {
	reVar := regexp.MustCompile(`\b` + regexp.QuoteMeta(varName) + `\b`)
	var g guardCache
	for i := range trs {
		tr := &trs[i]
		from := map[string]bool{}
		for _, f := range tr.From {
			from[f] = true
		}
		var keep []string
		for _, w := range g.at(tr.File, tr.Line) {
			if reVar.MatchString(w) {
				continue
			}
			if label, ok := strings.CutPrefix(w, "case "); ok && from[strings.TrimSpace(label)] {
				continue
			}
			keep = append(keep, w)
		}
		tr.When = keep
	}
}

const (
	stateMachineRefLimit  = 2000
	stateMachineFileLimit = 300
)

// StatesResult は状態変数の遷移表。
type StatesResult struct {
	Struct  string              `json:"struct,omitempty"` // --type で絞った struct
	Summary search.StateSummary `json:"summary"`
	// Files は代入のあるファイルの数、Scanned は読んだファイル（名前が出てくるファイル）の数
	Files     int    `json:"files"`
	Scanned   int    `json:"scanned"`
	Truncated bool   `json:"truncated,omitempty"`
	Engine    string `json:"engine,omitempty"`
}

// States は状態変数を遷移表として読む。どの状態から・どの関数で・どの行で
// どの状態へ移るか。遷移元は代入の行ではなく囲む case / if から決まるので、
// 参照の一覧からは組み立て直せない。
func (e *Engine) States(ctx context.Context, varName, dir, glob string) (StatesResult, error) {
	return e.StatesOf(ctx, varName, "", dir, glob)
}

// StatesOf は States に、変数を struct のメンバーとして 1 つの型に絞る指定（typ）を足したもの。
// `state` のような名前は何十もの struct にあり、混ぜると別々の状態機械が 1 つの表になる。
func (e *Engine) StatesOf(ctx context.Context, varName, typ, dir, glob string) (StatesResult, error) {
	if !reIdentifier.MatchString(varName) {
		return StatesResult{}, errors.New("var must be an identifier (without the struct prefix: hand_state, not s->hand_state)")
	}
	scope, err := e.Dir(dir)
	if err != nil {
		return StatesResult{}, err
	}
	if glob == "" {
		glob = sourceGlob
	}
	refs, truncated, engine, err := search.FindReferencesIn(ctx, search.RefQuery{
		Word: varName, Root: e.Root, Scope: scope, Limit: stateMachineRefLimit})
	if err != nil {
		return StatesResult{}, err
	}
	seen := map[string]bool{}
	var files []string
	for _, r := range refs {
		if seen[r.File] || !isCLike(r.File) {
			continue
		}
		seen[r.File] = true
		files = append(files, r.File)
		if len(files) >= stateMachineFileLimit {
			truncated = true
			break
		}
	}
	var keep func(search.StateTransition) bool
	owner := ""
	if typ != "" {
		owner = typ
		if ow, _, ok := search.StructMembers(e.Root, typ); ok {
			owner = ow
		}
		keep = func(tr search.StateTransition) bool {
			lines, err := search.CachedLines(tr.File)
			if err != nil || tr.Line < 1 || tr.Line > len(lines) {
				return false
			}
			ow, isMember := e.memberOwnerAt(tr.File, tr.Line, lines[tr.Line-1], varName)
			return isMember && ow == owner
		}
	}
	sm := search.AnalyzeStateMachine(ctx, files, varName, scope, glob, keep)
	noteTransitions(sm.Transitions, varName)
	with := map[string]bool{}
	for _, tr := range sm.Transitions {
		with[tr.File] = true
	}
	return StatesResult{
		Struct:    owner,
		Summary:   search.SummarizeStateMachine(sm, scope),
		Files:     len(with),
		Scanned:   len(files),
		Truncated: truncated,
		Engine:    engine,
	}, nil
}
