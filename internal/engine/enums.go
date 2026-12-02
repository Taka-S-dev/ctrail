package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- enum ----

// EnumItem は enum のメンバー1つ。
type EnumItem struct {
	Name  string `json:"name"`
	Expr  string `json:"expr,omitempty"`  // = の右辺
	Value string `json:"value,omitempty"` // 10 進。決まらなければ空
	Hex   string `json:"hex,omitempty"`
	Line  int    `json:"line"`
	// Cond はメンバーを囲む #if（外側から）
	Cond    []string `json:"cond,omitempty"`
	Comment string   `json:"comment,omitempty"`
	Why     string   `json:"why,omitempty"` // 値が決まらない理由
}

// EnumInfo は enum 1つ。
type EnumInfo struct {
	Tag     string     `json:"tag,omitempty"`
	Typedef string     `json:"typedef,omitempty"`
	File    string     `json:"file"`
	Line    int        `json:"line"`
	Members []EnumItem `json:"members"`
	// Asked は問い合わせがメンバーの名前だったとき、そのメンバー
	Asked string `json:"asked,omitempty"`
}

type EnumResult struct {
	Query string     `json:"query"`
	Enums []EnumInfo `json:"enums"`
	Hint  string     `json:"hint,omitempty"`
}

// enumLookups は enum 1つの式を計算するときに索引を引く回数の上限。
const enumLookups = 48

var reTypedefEnumAlias = regexp.MustCompile(`\btypedef\s+enum\s+([A-Za-z_]\w*)\s+\**\s*([A-Za-z_]\w*)\s*;`)

// Enum は enum の値の一覧を返す。name は enum の名前、typedef の名前、メンバーの名前の
// どれでもよい。値は明示の式（別のメンバーやマクロも辿る）と暗黙の数え上げで計算し、
// 本体の中の #if は各メンバーの条件として添える。
func (e *Engine) Enum(ctx context.Context, name string) (EnumResult, error) {
	res := EnumResult{Query: name, Enums: []EnumInfo{}}
	if !reIdentifier.MatchString(name) {
		return res, errors.New("not an identifier: " + name)
	}
	type at struct {
		file  string // 絶対パス
		line  int
		text  string
		asked bool
	}
	var spots []at
	add := func(hits []search.DefHit, word string) {
		for _, h := range hits {
			switch h.Kind {
			case "enum", "enum_member", "typedef":
			default:
				continue
			}
			if h.Kind == "typedef" {
				// typedef enum foo foo_t; は foo の本体へ
				if m := reTypedefEnumAlias.FindStringSubmatch(h.Text); m != nil && m[2] == word {
					for _, g := range e.enumDefs(ctx, m[1]) {
						if g.Kind == "enum" {
							spots = append(spots, at{file: g.File, line: g.Line, text: g.Text})
						}
					}
					continue
				}
			}
			spots = append(spots, at{file: h.File, line: h.Line, text: h.Text, asked: h.Kind == "enum_member"})
		}
	}
	add(e.enumDefs(ctx, name), name)
	seen := map[string]bool{}
	var resolve func(string) (string, bool)
	isType := e.lazyCastTypes()
	for _, s := range spots {
		lines, err := search.CachedLines(s.file)
		if err != nil {
			continue
		}
		// 索引が古くて行がずれていたら、索引が覚えている行の文面で探し直す
		b, ok := search.EnumAt(lines, search.HealLine(s.file, s.line, s.text))
		if !ok {
			continue
		}
		key := s.file + ":" + strconv.Itoa(b.Open)
		if seen[key] {
			continue
		}
		seen[key] = true
		if resolve == nil {
			resolve = search.ConstResolverProfile(ctx, e.Root, enumLookups, e.ActiveProfile(ctx))
		}
		b.Eval(resolve, isType)
		info := EnumInfo{Tag: b.Tag, Typedef: b.Typedef, File: e.Rel(s.file), Line: b.Head, Members: make([]EnumItem, 0, len(b.Members))}
		for _, m := range b.Members {
			info.Members = append(info.Members, enumItem(m))
			if s.asked && m.Name == name {
				info.Asked = name
			}
		}
		res.Enums = append(res.Enums, info)
	}
	if len(res.Enums) == 0 {
		res.Hint = "no enum found for " + name + " (looked for an enum tag, a typedef of an enum and an enumerator)"
		if types := e.typeNames(); types != nil && !e.knownName(ctx, name) {
			res.Hint = e.unknownNameHint(name, "enum or enumerator", nil)
		}
		if !search.CtagsIndexed(e.Root) {
			res.Hint += "; there is no ctags index, which holds enums and their members: run index"
		}
	}
	return res, nil
}

func enumItem(m search.EnumMember) EnumItem {
	it := EnumItem{Name: m.Name, Expr: m.Expr, Line: m.Line, Cond: m.Cond, Comment: m.Comment}
	if it.Expr == "?" {
		it.Expr = ""
	}
	if m.Known {
		it.Value, it.Hex = formatValue(m.Value)
	} else {
		it.Why = m.Why
	}
	return it
}

func formatValue(v int64) (string, string) {
	if v < 0 {
		return strconv.FormatInt(v, 10), ""
	}
	return strconv.FormatInt(v, 10), "0x" + strconv.FormatInt(v, 16)
}

// enumDefs は name の定義を ctags から引く（enum と、そのメンバーの kind を持つのは ctags
// だけ）。ctags の索引が無ければ、gtags か文字列の検索で見つけた行を渡す — EnumAt が
// 行の形から enum かどうかを確かめる。
func (e *Engine) enumDefs(ctx context.Context, name string) []search.DefHit {
	if search.CtagsIndexed(e.Root) {
		if hs, err := search.CtagsFindDefinitions(name, e.Root); err == nil && len(hs) > 0 {
			return hs
		}
	}
	d, err := e.Definition(ctx, name, "", "")
	if err != nil {
		return nil
	}
	var out []search.DefHit
	for _, h := range d.Hits {
		kind := h.Kind
		switch kind {
		case "enum", "enum_member", "typedef":
		default:
			// gtags の行は kind を細かく持たないので、行の形で enum の頭とみなす
			kind = "enum_member"
			if strings.Contains(h.Text, "enum") {
				kind = "enum"
			}
		}
		out = append(out, search.DefHit{File: e.Abs(h.File), Line: h.Line, Text: h.Text, Kind: kind})
	}
	return out
}

// lazyCastTypes はキャストの型の判定を、初めて要るときに作る（索引の typedef の表を
// 読むのは数秒かかりうるので、キャストの無い enum では読まない）。
func (e *Engine) lazyCastTypes() func(string) bool {
	var f func(string) bool
	return func(name string) bool {
		if f == nil {
			f = search.CastTypes(e.Root)
		}
		return f(name)
	}
}

// ---- value ----

// ValueHit は値が一致した定数1つ。
type ValueHit struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // "enum" / "define"
	// Value は --bits のときの、この定数の値（16 進）
	Value string `json:"value,omitempty"`
	File  string `json:"file"`
	Line  int    `json:"line"`
	// Family は定数の仲間: enum ならその名前、#define なら並んだ #define に共通の名前の頭（SSL_R_*）
	Family  string   `json:"family,omitempty"`
	Expr    string   `json:"expr,omitempty"`
	Cond    []string `json:"cond,omitempty"`
	Comment string   `json:"comment,omitempty"`
}

type ValueResult struct {
	Value  string     `json:"value"`
	Hex    string     `json:"hex,omitempty"`
	Prefix string     `json:"prefix,omitempty"`
	Hits   []ValueHit `json:"hits"`
	// Checked は値を計算できた定数の数、Unknown は計算できなかった数
	Checked   int  `json:"checked"`
	Unknown   int  `json:"unknown,omitempty"`
	Truncated bool `json:"truncated,omitempty"`
	// Bits は --bits の答え（値をビットの和として読んだもの）
	Bits *BitsAnswer `json:"bits,omitempty"`
	Hint string      `json:"hint,omitempty"`
}

// ValueOptions は value の問い合わせ。
type ValueOptions struct {
	Value  string
	Prefix string
	Limit  int
	// Bits は、値に等しい定数ではなく、値を作るビットの定数を探すこと（フラグの値を読む）
	Bits bool
}

const (
	valueMaxHits = 100
)

// ParseValue はログの数値を読む（10 進、0x の 16 進、0 始まりの 8 進、負の数、u/l の接尾辞）。
func ParseValue(s string) (int64, error) {
	t := strings.TrimRight(strings.TrimSpace(s), "uUlL")
	n, err := strconv.ParseInt(t, 0, 64)
	if err != nil {
		if u, uerr := strconv.ParseUint(t, 0, 64); uerr == nil {
			return int64(u), nil
		}
		return 0, fmt.Errorf("not an integer: %s", s)
	}
	return n, nil
}

// Values は値が value に等しい enum のメンバーと #define を探す（ログの state=7 が
// どの定数か）。prefix を渡すと名前の頭で絞る（SSL_R_、TLS_ST_）。候補は ctags の
// 索引から集め、enum は本体を読んで数え、#define は置換部を計算する。
func (e *Engine) Values(ctx context.Context, value, prefix string, limit int) (ValueResult, error) {
	return e.ValuesWith(ctx, ValueOptions{Value: value, Prefix: prefix, Limit: limit})
}

// valueExpandMax は value の 1 回の問いで、展開してから計算する #define の数の上限。
const (
	valueExpandMax    = 48
	valueExpandBudget = 200 * time.Millisecond
)

// reCallInExpr は式の中の呼び出しの形（BIT(1)、_IOR(...)）。
var reCallInExpr = regexp.MustCompile(`[A-Za-z_]\w*\s*\(`)

// mayExpandToConst は、#define の置換部 expr が、関数形式のマクロを展開すれば整数に
// なりうるか。呼び出しの形が無ければ展開しても変わらない。sizeof などは展開しても
// 計算できない。
func mayExpandToConst(expr string) bool {
	for _, w := range []string{"sizeof", "offsetof", "typeof", "__builtin", "\""} {
		if strings.Contains(expr, w) {
			return false
		}
	}
	return reCallInExpr.MatchString(expr)
}

// ValuesWith は Values に --bits を足したもの。Bits なら、値のビットに収まる（0 でない）
// 定数を全部集め、1 ビットの定数で値を組み立てる（bits.go）。
func (e *Engine) ValuesWith(ctx context.Context, o ValueOptions) (ValueResult, error) {
	value, prefix, limit := o.Value, o.Prefix, o.Limit
	n, err := ParseValue(value)
	if err != nil {
		return ValueResult{}, err
	}
	if o.Bits && n <= 0 {
		return ValueResult{}, errors.New("--bits needs a positive value")
	}
	var bitCands []ValueHit
	var bitVals []int64
	if limit <= 0 {
		limit = valueMaxHits
	}
	res := ValueResult{Prefix: prefix, Hits: []ValueHit{}}
	res.Value, res.Hex = formatValue(n)
	if !search.CtagsIndexed(e.Root) {
		return res, errors.New("value needs the ctags index (it lists every enum member and #define): run index")
	}
	tags, err := search.CtagsConstants(e.Root, prefix)
	if err != nil {
		return res, err
	}
	isType := e.lazyCastTypes()

	defs := map[string][]search.ConstTag{}
	type group struct {
		file string
		line int
	}
	groups := map[string]*group{}
	var order []string
	for _, t := range tags {
		if t.Kind == 'd' {
			defs[t.Name] = append(defs[t.Name], t)
			continue
		}
		k := t.File + "\x00" + t.Scope
		if g, ok := groups[k]; ok {
			g.line = min(g.line, t.Line)
			continue
		}
		groups[k] = &group{file: t.File, line: t.Line}
		order = append(order, k)
	}
	// 同じファイルの enum を続けて読む（コメントを除く作業をファイルごとに1回にする）
	sort.SliceStable(order, func(i, j int) bool { return groups[order[i]].file < groups[order[j]].file })

	// 名前 → 置換部。#define はファイルから読み、同じ名前の定義が食い違えば決めない。
	// enum の値は読んだ順に足す
	enumVals := map[string]string{}
	enumBad := map[string]bool{}
	memo := map[string]string{}
	memoOK := map[string]bool{}
	evaluating := map[string]bool{}
	prof := e.ActiveProfile(ctx)
	var resolve func(string) (string, bool)
	resolve = func(name string) (string, bool) {
		// ビルドの設定が値を与える名前（--define BLCKSZ=8192）はその値を使う
		switch st, v, _ := prof.Lookup(name); st {
		case 1:
			return v, strings.TrimSpace(v) != ""
		case -1:
			return "", false
		}
		if ok, hit := memoOK[name]; hit {
			return memo[name], ok
		}
		if evaluating[name] {
			return "", false
		}
		evaluating[name] = true
		defer delete(evaluating, name)
		expr, ok := "", false
		if v, hit := enumVals[name]; hit && !enumBad[name] && len(defs[name]) == 0 {
			expr, ok = v, true
		} else if ds := e.keepBuiltConsts(ctx, defs[name]); len(ds) > 0 {
			expr, ok = uniqueDefine(ds)
		} else {
			// 集めた範囲（名前の頭）の外の名前は索引を二分探索で引く。gtags や文字列の
			// 検索は1回ずつプロセスを起こすので、何千もの定数には使えない
			expr, ok = e.constFromTags(name, resolve, isType)
		}
		memo[name], memoOK[name] = expr, ok
		return expr, ok
	}

	match := func(h ValueHit) {
		if len(res.Hits) >= limit {
			res.Truncated = true
			return
		}
		res.Hits = append(res.Hits, h)
	}
	// consider は値 v の定数を答えに入れるか決める。--bits なら、値のビットに収まる定数を集める
	consider := func(v int64, h ValueHit) {
		if v == n {
			match(h)
		}
		if o.Bits && v > 0 && v&^n == 0 {
			h.Value = "0x" + strconv.FormatInt(v, 16)
			bitCands = append(bitCands, h)
			bitVals = append(bitVals, v)
		}
	}

	seen := map[string]bool{}
	curFile := ""
	var ef *search.EnumFile
	for _, k := range order {
		if ctx.Err() != nil {
			res.Truncated = true
			break
		}
		g := groups[k]
		if curFile != g.file {
			lines, err := search.CachedLines(g.file)
			if err != nil {
				continue
			}
			curFile, ef = g.file, search.NewEnumFile(lines)
		}
		b, ok := ef.At(g.line)
		if !ok {
			continue
		}
		key := g.file + ":" + strconv.Itoa(b.Open)
		if seen[key] {
			continue
		}
		seen[key] = true
		b.Eval(resolve, isType)
		family := b.Typedef
		if family == "" && b.Tag != "" {
			family = "enum " + b.Tag
		}
		if family == "" {
			family = "enum at " + e.Rel(g.file) + ":" + strconv.Itoa(b.Head)
		}
		for _, m := range b.Members {
			if m.Known {
				v := strconv.FormatInt(m.Value, 10)
				if old, dup := enumVals[m.Name]; dup && old != v {
					enumBad[m.Name] = true
				}
				enumVals[m.Name] = v
			}
			if prefix != "" && !strings.HasPrefix(m.Name, prefix) {
				continue
			}
			if !m.Known {
				res.Unknown++
				continue
			}
			res.Checked++
			consider(m.Value, ValueHit{Name: m.Name, Kind: "enum", File: e.Rel(g.file), Line: m.Line, Family: family, Expr: strings.Trim(m.Expr, "?"), Cond: m.Cond, Comment: m.Comment})
		}
	}
	// enum の値が揃ってから、それを使う #define を計算する
	memo, memoOK = map[string]string{}, map[string]bool{}
	expandTries, expandStart := 0, time.Now()
	addDefine := func(name, file string, line int, expr string) {
		v, ok := literalValue(expr)
		if !ok {
			v, ok = search.EvalConstExpr(expr, resolve, isType)
		}
		if !ok && expandTries < valueExpandMax && time.Since(expandStart) < valueExpandBudget && mayExpandToConst(expr) {
			// BIT(1) のような関数形式のマクロを通した値は、展開してから計算する。展開は
			// 1 回ごとに定義を引くので、回数と時間に上限を付ける（超えた分は分からないに数える）
			expandTries++
			ectx, cancel := context.WithDeadline(ctx, expandStart.Add(valueExpandBudget))
			v, _, ok = e.valueByExpansion(ectx, &Loc{File: e.Rel(file), Line: line}, name)
			cancel()
		}
		if !ok {
			res.Unknown++
			return
		}
		res.Checked++
		if v == n || o.Bits && v > 0 && v&^n == 0 {
			consider(v, ValueHit{Name: name, Kind: "define", File: e.Rel(file), Line: line, Family: defineFamily(file, line, name), Expr: expr})
		}
	}
	if prefix != "" {
		// 索引のパターンは #define の名前までしか持たないので、置換部はファイルから読む
		names := make([]string, 0, len(defs))
		for name := range defs {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if ctx.Err() != nil {
				res.Truncated = true
				break
			}
			for _, d := range defs[name] {
				if expr, ok := defineExpr(d); ok {
					addDefine(name, d.File, d.Line, expr)
				}
			}
		}
	} else {
		// 名前の頭が無いと #define は数十万になり、全部のファイルは読めない。値を素の
		// 数で書いた #define（#define X 7、0x7、(7U)）だけを文字列の検索で拾う
		pat := literalDefinePattern(n)
		if o.Bits {
			// 値のビットそれぞれを素の数で書いた #define も拾う
			alts := []string{"(?:" + pat + ")"}
			for b := 0; b < 63; b++ {
				if v := int64(1) << b; n&v != 0 && v != n {
					alts = append(alts, "(?:"+literalDefinePattern(v)+")")
				}
			}
			pat = strings.Join(alts, "|")
		}
		ms, err := search.Search(ctx, search.Options{
			Pattern: pat, Dir: e.Root, Regex: true, CaseSensitive: true,
			FileGlob: sourceGlob, ContextLines: -1,
		})
		if err != nil {
			return res, err
		}
		for _, m := range ms {
			lines, err := search.CachedLines(m.File)
			if err != nil {
				continue
			}
			dm := reFamilyDefine.FindStringSubmatch(strings.TrimSpace(m.Text))
			if dm == nil {
				continue
			}
			if expr, ok := search.DefineValueText(lines, m.Line, dm[1]); ok {
				addDefine(dm[1], m.File, m.Line, expr)
			}
		}
	}
	sort.SliceStable(res.Hits, func(i, j int) bool {
		a, b := res.Hits[i], res.Hits[j]
		if a.Kind != b.Kind {
			return a.Kind == "enum"
		}
		if a.Family != b.Family {
			return a.Family < b.Family
		}
		return a.Name < b.Name
	})
	var hints []string
	if o.Bits {
		res.Bits = decomposeBits(n, bitCands, bitVals)
		if len(res.Bits.Parts) == 0 {
			what := "no single-bit enum member or #define"
			if prefix != "" {
				what += " starting with " + prefix
			}
			hints = append(hints, what+" fits the bits of "+res.Hex)
		}
	}
	if len(res.Hits) == 0 && !o.Bits {
		what := "no enum member or #define"
		if prefix != "" {
			what += " starting with " + prefix
		}
		hints = append(hints, what+" equals "+res.Value)
	}
	if res.Truncated {
		hints = append(hints, "stopped at "+strconv.Itoa(limit)+" matches; pass --prefix to narrow")
	}
	if res.Unknown > 0 {
		h := strconv.Itoa(res.Unknown) + " constants have no computable value (an #if branch changes the count, or the value uses sizeof, a cast to a pointer or a name with no #define)"
		if prefix == "" {
			h += "; pass --prefix to follow more of them"
		}
		hints = append(hints, h)
	}
	if prefix == "" {
		hints = append(hints, "#defines were matched only when written as a plain number; pass --prefix to also compute those written as expressions")
	}
	res.Hint = strings.Join(hints, "; ")
	return res, nil
}

// constFromTags は名前を tags で引き、#define の置換部か enum のメンバーの値を返す。
func (e *Engine) constFromTags(name string, resolve func(string) (string, bool), isType func(string) bool) (string, bool) {
	hits, err := search.CtagsFindDefinitions(name, e.Root)
	if err != nil || len(hits) == 0 {
		return "", false
	}
	var ds []search.ConstTag
	val := ""
	for _, h := range hits {
		switch h.Kind {
		case "define":
			ds = append(ds, search.ConstTag{Name: name, File: h.File, Line: h.Line, Kind: 'd', Text: h.Text})
		case "enum_member":
			lines, err := search.CachedLines(h.File)
			if err != nil {
				return "", false
			}
			b, ok := search.EnumAt(lines, search.HealLine(h.File, h.Line, h.Text))
			if !ok {
				return "", false
			}
			b.Eval(resolve, isType)
			found := false
			for _, m := range b.Members {
				if m.Name != name {
					continue
				}
				v := strconv.FormatInt(m.Value, 10)
				if !m.Known || (val != "" && val != v) {
					return "", false
				}
				val, found = v, true
			}
			if !found {
				return "", false
			}
		}
	}
	if len(ds) > 0 {
		if val != "" {
			return "", false // 同じ名前の #define と enum のメンバー
		}
		return uniqueDefine(ds)
	}
	return val, val != ""
}

// keepBuiltConsts はビルドの設定で切れている #define を外す（設定が無ければそのまま）。
// 全部が切れているときもそのまま返す（値なしと言い切らない）。
func (e *Engine) keepBuiltConsts(ctx context.Context, ds []search.ConstTag) []search.ConstTag {
	if len(ds) < 2 || e.ActiveProfile(ctx) == nil {
		return ds
	}
	var out []search.ConstTag
	for _, d := range ds {
		if !e.compiledOut(ctx, d.File, d.Line) {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return ds
	}
	return out
}

// defineExpr は #define の置換部をファイルから読む（索引のパターンは名前までしか持たない）。
func defineExpr(d search.ConstTag) (string, bool) {
	lines, err := search.CachedLines(d.File)
	if err != nil {
		return "", false
	}
	line := d.Line
	if line < 1 || line > len(lines) || !strings.Contains(lines[line-1], d.Name) {
		line = search.HealLine(d.File, d.Line, d.Text)
	}
	return search.DefineValueText(lines, line, d.Name)
}

// uniqueDefine は同じ名前の #define の置換部が1つに決まるときに返す。
func uniqueDefine(ds []search.ConstTag) (string, bool) {
	uniq := ""
	for _, d := range ds {
		expr, ok := defineExpr(d)
		if !ok {
			return "", false
		}
		norm := strings.Join(strings.Fields(expr), " ")
		if uniq != "" && norm != uniq {
			return "", false
		}
		uniq = norm
	}
	return uniq, uniq != ""
}

// literalDefinePattern は値 n を素の数で書いた #define の行の正規表現（10 進・16 進・8 進）。
func literalDefinePattern(n int64) string {
	neg := ""
	if n < 0 {
		neg, n = `-\s*`, -n
	}
	alts := []string{strconv.FormatInt(n, 10), "0[xX]0*" + hexClass(strconv.FormatInt(n, 16))}
	if n > 0 {
		alts = append(alts, "0+"+strconv.FormatInt(n, 8))
	} else {
		alts = append(alts, "0+")
	}
	return `^\s*#\s*define\s+[A-Za-z_]\w*\s+\(?\s*` + neg + `(?:` + strings.Join(alts, "|") + `)[uUlL]*\s*\)?\s*(?:/[*/].*)?$`
}

// hexClass は 16 進の字を大文字小文字どちらでも合うようにする。
func hexClass(h string) string {
	var b strings.Builder
	for _, c := range h {
		if c >= 'a' && c <= 'f' {
			b.WriteString("[" + string(c) + string(c-32) + "]")
		} else {
			b.WriteRune(c)
		}
	}
	return b.String()
}

var reIntLiteral = regexp.MustCompile(`^\(?\s*(-?\s*(?:0[xX][0-9a-fA-F]+|[0-9]+))[uUlL]*\s*\)?$`)

// literalValue は置換部が素の整数リテラルなら、式の計算を通さずに読む（数が多いので）。
func literalValue(expr string) (int64, bool) {
	m := reIntLiteral.FindStringSubmatch(strings.TrimSpace(expr))
	if m == nil {
		return 0, false
	}
	// 0 始まりは C と同じく 8 進に読まれる（089 は誤りになる）
	v, err := strconv.ParseInt(strings.ReplaceAll(m[1], " ", ""), 0, 64)
	return v, err == nil
}

var reFamilyDefine = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_]\w*)`)

// defineFamily は並んだ #define に共通の名前の頭（SSL_R_*）を返す。名前を _ で区切った
// 頭ごとに、その頭を持つ #define が前後に途切れず何行続くかを数え、短い頭から長い頭へ
// 進んで列が一番大きく縮む手前の頭を選ぶ（SSL_ から SSL_R_ で縮むより、SSL_R_ から
// SSL_R_BAD_ で縮む数のほうが多いので SSL_R_）。同じ縮み方なら長い頭を取る。
func defineFamily(file string, line int, name string) string {
	lines, err := search.CachedLines(file)
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	var prefixes []string
	for i := 1; i < len(name)-1; i++ {
		if name[i] == '_' && name[i-1] != '_' {
			prefixes = append(prefixes, name[:i+1])
		}
	}
	if len(prefixes) == 0 {
		return ""
	}
	run := func(p string) int {
		count := 1
		for _, step := range []int{-1, 1} {
			for i, k := line-1+step, 0; i >= 0 && i < len(lines) && k < 3000; i, k = i+step, k+1 {
				t := strings.TrimSpace(lines[i])
				if m := reFamilyDefine.FindStringSubmatch(t); m != nil {
					if !strings.HasPrefix(m[1], p) {
						break
					}
					count++
					continue
				}
				// コメント・#if・続きの行は列を切らない。空行は切る（仲間ごとに空行で分けて書く）
				if strings.HasPrefix(t, "#") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "//") || strings.HasSuffix(t, `\`) {
					continue
				}
				if i > 0 && strings.HasSuffix(strings.TrimSpace(lines[i-1]), `\`) {
					continue
				}
				break
			}
		}
		return count
	}
	runs := make([]int, len(prefixes)+1)
	for i, p := range prefixes {
		runs[i] = run(p)
	}
	runs[len(prefixes)] = 1 // 名前そのもの
	best, drop := -1, -1
	for i := 0; i < len(prefixes); i++ {
		if runs[i] < 2 {
			break
		}
		if d := runs[i] - runs[i+1]; d >= drop {
			best, drop = i, d
		}
	}
	if best < 0 {
		return ""
	}
	return prefixes[best] + "*"
}
