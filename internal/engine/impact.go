package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

const (
	impactDefaultDepth = 3
	impactMaxDepth     = 6
	impactDefaultLimit = 200
	impactTimeBudget   = 60 * time.Second
)

type ImpactOptions struct {
	Word  string
	Depth int
	Dir   string
	Limit int // 辿る関数の数の上限
	// Type を渡すと、Word をその struct のメンバーとして使う所だけから始める
	Type string
}

// ImpactFunc は影響が届く関数の1件。
type ImpactFunc struct {
	Func     string `json:"func"`
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`      // 関数の定義行
	Via      string `json:"via"`                 // この関数が呼んでいる（または使っている）もの
	CallLine int    `json:"call_line,omitempty"` // その行
	Uses     int    `json:"uses,omitempty"`      // 関数でない名前を何か所で使っているか（1段目のみ）
	Entry    bool   `json:"entry,omitempty"`     // これを呼んでいる所が見つからない（外からの入口かもしれない）
	// Table は関数ではなく、関数ポインタの表（初期化子で Via を持つ変数）。
	// 表を使っている所を名前で辿るので、表を通した呼び出しも1段先まで追える
	Table bool  `json:"table,omitempty"`
	Cond  *Cond `json:"cond,omitempty"` // 呼び出し（使用）の行を囲む #if
	// Slot は、Table のとき、関数が入っている構造体の型とメンバー
	Slot *Slot `json:"slot,omitempty"`
	slot *Slot // 次の段で、表のメンバーを通して呼ぶ所を引くため（Slot と同じ）
	// PointerOnly は呼び出し元が関数ポインタの登録しか見つからないこと。
	// 直接の呼び出しは無いので、ここから先は表を通した呼び出しを手で追う
	PointerOnly bool `json:"pointer_only,omitempty"`
	// How は Via との関係が呼び出しでないときの言い方（"uses" / "stores" /
	// "takes the address of" / "passes" / "returns"、表のメンバーを通した呼び出しは
	// "calls ->m of"）。空なら呼び出し
	How string `json:"how,omitempty"`
}

type ImpactLevel struct {
	Depth int          `json:"depth"`
	Funcs []ImpactFunc `json:"funcs"`
}

// Registration は関数ポインタの表などで名前を渡している所。そこから先は文字では辿れない。
type Registration struct {
	Name string `json:"name"`
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text,omitempty"`
}

type DirCount struct {
	Dir   string `json:"dir"`
	Funcs int    `json:"funcs"`
}

type ImpactResult struct {
	Word          string         `json:"word"`
	Kind          string         `json:"kind"` // 一番それらしい定義の種類。見つからなければ空
	Defs          []Loc          `json:"defs"`
	Levels        []ImpactLevel  `json:"levels"`
	Total         int            `json:"total_funcs"`
	Registrations []Registration `json:"registrations,omitempty"`
	Entries       []string       `json:"entries,omitempty"`
	ByDir         []DirCount     `json:"by_dir,omitempty"`
	FileScope     []string       `json:"file_scope,omitempty"` // 関数の外での使用（初期化子・マクロ定義など）
	Truncated     bool           `json:"truncated,omitempty"`
	// Struct は --type で絞った struct
	Struct string `json:"struct,omitempty"`
	// Untyped は --type のとき、受け手の型を辿れずに辿らなかった使用の数（その struct の
	// メンバーかもしれない）。UntypedAt はその場所（上限まで）
	Untyped   int      `json:"untyped,omitempty"`
	UntypedAt []string `json:"untyped_at,omitempty"`
	// Dropped は名前は合うが、別のファイルにある同名の定義（static）に届く呼び出しとして外した数
	Dropped int `json:"dropped,omitempty"`
	// CompiledOut はビルドの設定で切れているとして落とした行の数（only-built）
	CompiledOut int    `json:"compiled_out,omitempty"`
	Hint        string `json:"hint,omitempty"`
}

// Impact は名前を変えたときに影響が届きうる関数を、段ごとに並べる。
//
// 関数なら呼び出し元を上へ辿る。マクロ・変数・型・メンバーなら、まず使っている
// 関数を集め（参照を関数ごとにまとめる）、そこから呼び出し元を辿る。
// 関数ポインタの表に名前を渡している所は Registrations に分けて返す。そこから
// 先は文字の検索では追えないので、見落としの出やすい場所として示す。
func (e *Engine) Impact(ctx context.Context, o ImpactOptions) (ImpactResult, error) {
	// 取り込みの閉包の印は、この問い合わせの中では 1 回だけ確かめる（visibility.go）
	ctx = withVisScope(ctx)
	res := ImpactResult{Word: o.Word, Defs: []Loc{}, Levels: []ImpactLevel{}}
	// `name@file` は、同じ名前のうちそのファイルの定義の影響だけを見る
	word, defFile := splitQualified(o.Word)
	if !reIdentifier.MatchString(word) {
		return res, errors.New("pass an identifier (function, macro, variable, type or member)")
	}
	depth := o.Depth
	if depth <= 0 {
		depth = impactDefaultDepth
	}
	depth = clamp(depth, 1, impactMaxDepth)
	limit := o.Limit
	if limit <= 0 {
		limit = impactDefaultLimit
	}
	deadline := time.Now().Add(impactTimeBudget)
	over := func() bool { return time.Now().After(deadline) || ctx.Err() != nil }

	def, err := e.Definition(ctx, o.Word, "", o.Dir)
	if err != nil {
		return res, err
	}
	isFunc := false
	for _, h := range def.Hits {
		res.Defs = append(res.Defs, Loc{File: h.File, Line: h.Line})
		if h.Kind == "func" {
			isFunc = true
		}
	}
	if len(def.Hits) > 0 {
		res.Kind = def.Hits[0].Kind
	}

	// 関数は（名前, 定義のファイル）で数える。別のファイルの同名の static は別物
	visited := map[string]bool{word + "@" + defFile: true}
	var level []ImpactFunc
	var regSeen = map[string]bool{}
	addReg := func(name string, s search.CallSite) {
		key := s.File + ":" + strconv.Itoa(s.CallLine)
		if regSeen[key] {
			return
		}
		regSeen[key] = true
		res.Registrations = append(res.Registrations, Registration{Name: name, File: e.Rel(s.File), Line: s.CallLine, Text: strings.TrimSpace(s.Text)})
	}

	// 1段目: 直接の利用者
	if isFunc || len(def.Hits) == 0 {
		sites, _, truncated, dropped, err := e.callerSitesOf(ctx, word, defFile, o.Dir, "")
		if err != nil {
			return res, err
		}
		res.Dropped += dropped
		// 本体で呼んでいるマクロ（ラッパー）越しの呼び出し元。直接が少ないときだけ（callers と同じ）
		if len(sites) < macroCallersBelow {
			ms, mvia, _ := e.macroCallerSites(ctx, word, o.Dir, "")
			for k, s := range ms {
				if e.onlyBuilt(ctx) && e.compiledOut(ctx, s.File, s.CallLine) {
					countDropped(ctx, 1)
					continue
				}
				s.Text = s.Text + "  /* via macro " + mvia[k] + " */"
				sites = append(sites, s)
			}
		}
		res.Truncated = res.Truncated || truncated
		level = e.impactFromSites(word, sites, false, visited, addReg)
	} else {
		// 関数名だけでまとめると、別のファイルの同名関数が1つに潰れる。
		// 参照を直接引いて (関数, ファイル) ごとに数える
		scope, err := e.Dir(o.Dir)
		if err != nil {
			return res, err
		}
		sites, _, truncated, err := search.FindRefSites(ctx, search.RefQuery{
			Word: word, Root: e.Root, Scope: scope, Limit: 20000,
		})
		if err != nil {
			return res, err
		}
		res.Truncated = res.Truncated || truncated
		// メンバーの名前は何十もの struct にあるので、--type ならその struct の分だけ
		if o.Type != "" {
			owner := o.Type
			if ow, _, ok := search.StructMembers(e.Root, o.Type); ok {
				owner = ow
			}
			res.Struct = owner
			kept := sites[:0:0]
			for _, s := range sites {
				switch e.refOfType(s.File, s.CallLine, s.Text, word, owner, useAny) {
				case typeMatch:
					kept = append(kept, s)
				case typeUnsure:
					// 型が分からない使用は辿らないが、数えて場所を出す（黙って落とさない）
					res.Untyped++
					if len(res.UntypedAt) < 30 {
						res.UntypedAt = append(res.UntypedAt, e.Rel(s.File)+":"+strconv.Itoa(s.CallLine)+"  "+strings.TrimSpace(s.Text))
					}
				}
			}
			sites = kept
		}
		sites = e.dropCompiledOut(ctx, sites)
		idx := map[string]int{}
		for _, s := range sites {
			if s.Func == "" {
				// 関数の外での使用（初期化子・マクロの定義・宣言など）
				if len(res.FileScope) < 30 {
					res.FileScope = append(res.FileScope, e.Rel(s.File)+":"+strconv.Itoa(s.CallLine)+"  "+strings.TrimSpace(s.Text))
				}
				continue
			}
			key := s.Func + "@" + s.File
			if i, ok := idx[key]; ok {
				level[i].Uses++
				continue
			}
			idx[key] = len(level)
			visited[s.Func+"@"+e.Rel(s.File)] = true
			level = append(level, ImpactFunc{Func: s.Func, File: e.Rel(s.File), Line: s.Line, Via: word, CallLine: s.CallLine, Uses: 1, Table: s.Table})
		}
	}
	sortImpact(level)
	stopped := ""
	if len(level) > limit {
		level = level[:limit]
		res.Truncated, stopped = true, fmt.Sprintf("reached --limit %d functions", limit)
	}
	res.Levels = append(res.Levels, ImpactLevel{Depth: 1, Funcs: level})
	res.Total = len(level)

	// 2段目から: 呼び出し元を上へ
	if stopped != "" {
		depth = 1
	}
	lookCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for d := 2; d <= depth && len(level) > 0; d++ {
		// 1段ぶんの呼び出し元をまとめて並列に引く（1照会に数百 ms かかる）。
		// まとめるのは元の順で行い、結果の並びを毎回同じにする
		found := e.callerSitesMany(lookCtx, level, o.Dir)
		var next []ImpactFunc
		for i := range level {
			if res.Total >= limit {
				res.Truncated, stopped = true, fmt.Sprintf("reached --limit %d functions", limit)
				break
			}
			if over() {
				res.Truncated, stopped = true, "ran out of time (60s)"
				break
			}
			f := &level[i]
			fs := found[i]
			if fs.err != nil {
				continue
			}
			sites := fs.sites
			res.Truncated = res.Truncated || fs.truncated
			res.Dropped += fs.dropped
			if len(sites) == 0 && len(fs.member) == 0 {
				// 表は呼ばれる物ではないので、使っている所が無くても入口ではない
				f.Entry = !f.Table
				continue
			}
			direct := false
			for _, s := range sites {
				if s.Func != "" && !s.Table && !s.Indirect {
					direct = true
					break
				}
			}
			f.PointerOnly = !direct && !f.Table
			got := e.impactFromSites(f.Func, sites, f.Table, visited, addReg)
			// 表のメンバーを通した呼び出しは辿っている（登録の一覧には出さない）
			if f.slot != nil {
				for _, g := range e.impactFromSites(f.Func, fs.member, true, visited, addReg) {
					g.How = "calls ->" + f.slot.Member + " of"
					got = append(got, g)
				}
			}
			// 呼び出し元の多い関数 1 つで上限を大きく越えないよう、ここでも切る
			if room := limit - res.Total; len(got) > room {
				got = got[:room]
				res.Truncated, stopped = true, fmt.Sprintf("reached --limit %d functions", limit)
			}
			res.Total += len(got)
			next = append(next, got...)
		}
		if res.Truncated {
			if len(next) > 0 {
				sortImpact(next)
				res.Levels = append(res.Levels, ImpactLevel{Depth: d, Funcs: next})
			}
			break
		}
		if len(next) == 0 {
			break
		}
		sortImpact(next)
		res.Levels = append(res.Levels, ImpactLevel{Depth: d, Funcs: next})
		level = res.Levels[len(res.Levels)-1].Funcs
	}

	// 入口と、ディレクトリごとの数
	dirs := map[string]int{}
	for li := range res.Levels {
		for _, f := range res.Levels[li].Funcs {
			if f.Entry {
				res.Entries = append(res.Entries, f.Func)
			}
			dirs[topDirs(f.File, 2)]++
		}
	}
	for d, n := range dirs {
		res.ByDir = append(res.ByDir, DirCount{Dir: d, Funcs: n})
	}
	sort.Slice(res.ByDir, func(i, j int) bool {
		if res.ByDir[i].Funcs != res.ByDir[j].Funcs {
			return res.ByDir[i].Funcs > res.ByDir[j].Funcs
		}
		return res.ByDir[i].Dir < res.ByDir[j].Dir
	})
	if len(res.ByDir) > 15 {
		res.ByDir = res.ByDir[:15]
	}

	switch {
	case res.Truncated:
		if stopped == "" {
			stopped = "a caller list was capped by the text-scan fallback"
		}
		res.Hint = "stopped early (" + stopped + "), so this is a lower bound; narrow with --dir, lower --depth or raise --limit"
	case len(res.Registrations) > 0 || res.Tables() > 0:
		res.Hint = "some uses go through function pointers; a table that holds the function is followed by its name, but calls through a copy of the pointer are not visible, so check those places by hand"
	case len(def.Hits) == 0:
		res.Hint = "no definition found; the callers were looked up by name only. " + def.Hint
	}
	e.noteImpact(ctx, &res)
	res.CompiledOut = droppedBuilt(ctx)
	return res, nil
}

// Tables は段の中にある関数ポインタの表の数（Total に含まれる）。
func (r ImpactResult) Tables() int {
	n := 0
	for _, lv := range r.Levels {
		for _, f := range lv.Funcs {
			if f.Table {
				n++
			}
		}
	}
	return n
}

type siteLookup struct {
	sites []search.CallSite
	// member は表のメンバーを通して呼んでいる所（表を名前で使う所とは分けて持つ）
	member    []search.CallSite
	truncated bool
	dropped   int
	err       error
}

// callerSitesMany は関数の並びそれぞれの呼び出し元を、8 本まで並列に引く。
// ctx が切れたものは err を持って返る。
func (e *Engine) callerSitesMany(ctx context.Context, fs []ImpactFunc, dir string) []siteLookup {
	out := make([]siteLookup, len(fs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range fs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				out[i].err = ctx.Err()
				return
			}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				out[i].err = ctx.Err()
				return
			}
			// 上の段の関数は、見つけたファイルで定義されている。同名の static を混ぜない
			sites, _, truncated, dropped, err := e.callerSitesOf(ctx, fs[i].Func, fs[i].File, dir, "")
			// 表なら、表のメンバーを通して呼んでいる所も（その表の中身を呼びうる所）
			var member []search.CallSite
			if err == nil && fs[i].Table && fs[i].slot != nil {
				member, _ = e.memberCallSites(ctx, *fs[i].slot, fs[i].Func)
				member = e.dropCompiledOut(ctx, member)
			}
			out[i] = siteLookup{sites: sites, member: member, truncated: truncated, dropped: dropped, err: err}
		}(i)
	}
	wg.Wait()
	return out
}

// impactFromSites は呼び出し元の一覧から、まだ見ていない関数を1段分にする。
// 関数の外の登録（関数ポインタの表）は addReg に回す。viaTable は via が関数ポインタの
// 表であること。表を名前で使う所（`OSSL_NELEM(ext_defs)`）はそのまま段として辿って
// いるので、「辿っていない登録」には数えない。
func (e *Engine) impactFromSites(via string, sites []search.CallSite, viaTable bool, visited map[string]bool, addReg func(string, search.CallSite)) []ImpactFunc {
	var out []ImpactFunc
	for _, s := range sites {
		if s.Func == "" {
			if !viaTable {
				addReg(via, s)
			}
			continue
		}
		// 表に入っている分は段の中に表として出すので、登録の一覧には重ねない
		if s.Indirect && !s.Table && !viaTable {
			addReg(via, s)
		}
		key := s.Func + "@" + e.Rel(s.File)
		if visited[key] {
			continue
		}
		visited[key] = true
		f := ImpactFunc{Func: s.Func, File: e.Rel(s.File), Line: s.Line, Via: via, CallLine: s.CallLine, Table: s.Table}
		switch {
		case viaTable && !s.Table:
			// 表は呼ばれる物ではない。要素数・添字・別名への代入はどれも表の使用
			f.How = "uses"
		case s.Indirect && !s.Table:
			f.How = useVerb(e.codeLine(s.File, s.CallLine, s.Text), via)
		}
		if s.Table {
			if slot, ok := e.tableSlot(s.File, s.Line, s.CallLine, via); ok {
				f.Slot, f.slot = &slot, &slot
			}
		}
		out = append(out, f)
	}
	return out
}

func sortImpact(fs []ImpactFunc) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].File != fs[j].File {
			return fs[i].File < fs[j].File
		}
		return fs[i].Line < fs[j].Line
	})
}

// topDirs はパスの先頭 n 段のディレクトリ（ルート直下のファイルは "."）。
func topDirs(p string, n int) string {
	parts := strings.Split(strings.ReplaceAll(p, "\\", "/"), "/")
	if len(parts) <= 1 {
		return "."
	}
	parts = parts[:len(parts)-1]
	if len(parts) > n {
		parts = parts[:n]
	}
	return strings.Join(parts, "/") + "/"
}

var (
	useAddrOf = `&\s*\(?\s*`
	useCast   = `(?:\([^()]*\)\s*)?`
)

// useVerb は、呼び出しでない行で name をどう使っているかの言い方を返す（空 = 呼び出し）。
// impact の段で「calls」と書くと、`OSSL_NELEM(ext_defs)`（表の要素数）や
// `s->handshake_func = f`（関数ポインタへの代入）まで呼び出しに見える。
func useVerb(line, name string) string {
	q := `\b` + regexp.QuoteMeta(name) + `\b`
	switch {
	case regexp.MustCompile(q + `\s*\(`).MatchString(line):
		return ""
	case regexp.MustCompile(useAddrOf + q).MatchString(line):
		return "takes the address of"
	case regexp.MustCompile(`(?:^|[^=!<>])=\s*` + useCast + q).MatchString(line):
		return "stores"
	case regexp.MustCompile(`\breturn\s+` + useCast + q).MatchString(line):
		return "returns"
	case regexp.MustCompile(`[(,]\s*` + useCast + q + `\s*[,)]`).MatchString(line):
		return "passes"
	}
	return "uses"
}

// codeLine は file の line 行の、コメントと文字列を落とした行（読めなければ text）。
func (e *Engine) codeLine(file string, line int, text string) string {
	lines, err := search.CachedLines(file)
	if err != nil || line < 1 || line > len(lines) {
		return text
	}
	return search.CodeLines(lines[line-1 : line])[0]
}
