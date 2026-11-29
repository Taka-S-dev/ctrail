package engine

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// C++ の修飾名（`ns::foo`、`Class::method`、`::foo`）の扱い。
//
// 引くのは最後の名前（foo、method）で、定義は ctags の索引が書く囲み（class: /
// namespace: / struct: / union: のフィールド）で絞る。索引に囲みが無い定義（gtags や
// 文字の検索で見つけたもの）は、同じ行の ctags の答えから囲みを借り、それも無ければ
// 定義の行に `Class::method` と書いてあるか（クラスの外で書いたメソッドの定義）で見る。
//
// 名前の検索なので、オーバーロード（引数の型の違い）、テンプレート、operator、
// デストラクタ（~Class）、仮想呼び出しの行き先は区別しない。呼び出し元と参照は、選んだ
// 定義のファイルまでは絞るが（NAME@FILE と同じ）、呼んでいる側の名前の解決（using、
// 実引数による探索）は見ない。

// scopedName は利用者が書いた名前を、囲みと最後の名前に分けたもの。
type scopedName struct {
	name      string   // 最後の名前
	scope     []string // 囲み（外側から）。`::foo` なら空で global が真
	global    bool     // `::foo`（グローバルの名前空間）
	qualified bool     // :: を含んでいた
}

// parseScoped は word を囲みと名前に分ける。どの部分も C の識別子でなければ ok が偽。
func parseScoped(word string) (scopedName, bool) {
	if !strings.Contains(word, "::") {
		return scopedName{name: word}, reIdentifier.MatchString(word)
	}
	q := scopedName{qualified: true}
	rest := word
	if strings.HasPrefix(rest, "::") {
		q.global = true
		rest = rest[2:]
	}
	parts := strings.Split(rest, "::")
	for _, p := range parts {
		if !reIdentifier.MatchString(p) {
			return scopedName{}, false
		}
	}
	q.name = parts[len(parts)-1]
	q.scope = parts[:len(parts)-1]
	return q, true
}

// scopeText は囲みを利用者向けに書いたもの（グローバルなら "::"）。
func (q scopedName) scopeText() string {
	if len(q.scope) == 0 {
		return "::"
	}
	return strings.Join(q.scope, "::")
}

// scopeFilter は定義の囲みを q に照らす。ctags の答えを位置ごとに控えて、囲みの無い
// ヒットに貸す（名前ごとに 1 回だけ引く）。
type scopeFilter struct {
	q      scopedName
	e      *Engine
	loaded bool
	byLoc  map[string]string // ファイル:行 → ctags の囲み
}

func (e *Engine) newScopeFilter(q scopedName) *scopeFilter {
	return &scopeFilter{q: q, e: e}
}

// scopeOf は h の囲みと、それが分かったかを返す。
func (f *scopeFilter) scopeOf(h search.DefHit) (string, bool) {
	if h.Scope != "" {
		return h.Scope, true
	}
	if !f.loaded {
		f.loaded = true
		f.byLoc = map[string]string{}
		if search.CtagsIndexed(f.e.Root) {
			hits, _ := search.CtagsFindDefinitions(f.q.name, f.e.Root)
			for _, c := range hits {
				f.byLoc[f.locOf(c)] = c.Scope
			}
		}
	}
	s, ok := f.byLoc[f.locOf(h)]
	return s, ok
}

func (f *scopeFilter) locOf(h search.DefHit) string {
	return f.e.Rel(f.e.Abs(h.File)) + ":" + strconv.Itoa(h.Line)
}

// match は h が q の囲みにある定義か。`inner::foo` は `ns::inner` の foo にも合う
// （外側を省いた書き方）。`::foo` は囲みの無い定義だけ。
func (f *scopeFilter) match(h search.DefHit) bool {
	want := strings.Join(f.q.scope, "::")
	got, known := f.scopeOf(h)
	if !known {
		// 囲みが分からない。クラスの外で書いた定義（`int Widget::draw()`）なら行にそう書いてある
		if len(f.q.scope) == 0 {
			return false
		}
		return strings.Contains(strings.ReplaceAll(h.Text, " ", ""), f.q.scope[len(f.q.scope)-1]+"::"+f.q.name)
	}
	if f.q.global {
		return got == want
	}
	return got == want || strings.HasSuffix(got, "::"+want)
}

// resolveScoped は word（`ns::foo`、`ns::foo@file`）を、名前で引く問い合わせ（callers）が
// 使える `foo@file` に直す。修飾名でなければ word のまま（q は nil）。囲みに合う関数の定義の
// ファイルが 1 つに決まればそのファイルを付け、決まらなければ名前だけにして note で言う。
// 合う定義が無ければ err。
func (e *Engine) resolveScoped(ctx context.Context, word string) (resolved, note string, q *scopedName, err error) {
	name, file := splitQualified(word)
	if !strings.Contains(name, "::") {
		return word, "", nil, nil
	}
	sq, ok := parseScoped(name)
	if !ok {
		return "", "", nil, errors.New("not an identifier: " + name + " (qualified names take identifiers joined by ::)")
	}
	r, err := e.Definition(ctx, word, "", "")
	if err != nil {
		return "", "", nil, err
	}
	files := map[string]bool{}
	var order []string
	for _, h := range r.Hits {
		if h.Kind != "func" || files[h.File] {
			continue
		}
		files[h.File] = true
		order = append(order, h.File)
	}
	if len(order) == 0 {
		msg := "no function definition of '" + sq.name + "' in the scope " + sq.scopeText()
		if r.Hint != "" {
			msg += ": " + r.Hint
		}
		return "", "", nil, errors.New(msg)
	}
	if file == "" && len(order) == 1 {
		file = order[0]
	}
	note = name + " was looked up as " + sq.name
	if file != "" {
		note += " (defined in " + file + ")"
		resolved = sq.name + "@" + file
	} else {
		note += " (" + strconv.Itoa(len(order)) + " files define it in that scope: " + strings.Join(order, ", ") + "; pass " + name + "@FILE to pick one)"
		resolved = sq.name
	}
	note += "; calls written with another scope are left out, unqualified calls are kept (C++ name lookup is not done)"
	return resolved, note, &sq, nil
}

// keepCalls は呼び出しのうち、呼び出しに書いた囲みが q に合うもの（と囲みを書いていないもの）を
// 残す。第 2 戻り値は外した数。
func (q *scopedName) keepCalls(sites []search.CallSite) ([]search.CallSite, int) {
	re := regexp.MustCompile(`((?:::\s*)?(?:[A-Za-z_]\w*\s*::\s*)*)\b` + regexp.QuoteMeta(q.name) + `\s*\(`)
	out := sites[:0:0]
	dropped := 0
	for _, s := range sites {
		ms := re.FindAllStringSubmatch(s.Text, -1)
		keep := len(ms) == 0 // 呼び出しの形が行に無い（関数ポインタとして渡すなど）
		for _, m := range ms {
			if q.callScopeMatches(m[1]) {
				keep = true
			}
		}
		if keep {
			out = append(out, s)
		} else {
			dropped++
		}
	}
	return out, dropped
}

// callScopeMatches は呼び出しの前に書いた囲み（`ns::`、`::`、空）が q に合うか。
// 囲みを書いていない呼び出しは、どの囲みの名前にも届きうるので合うとする。
func (q *scopedName) callScopeMatches(prefix string) bool {
	p := strings.Join(strings.Fields(prefix), "")
	if p == "" {
		return true
	}
	global := strings.HasPrefix(p, "::") // `::ns::foo(` は外側から書いた囲み
	got := strings.TrimSuffix(strings.TrimPrefix(p, "::"), "::")
	want := strings.Join(q.scope, "::")
	switch {
	case global:
		return got == want
	case q.global:
		return got == ""
	}
	return got == want || strings.HasSuffix(want, "::"+got) || strings.HasSuffix(got, "::"+want)
}
