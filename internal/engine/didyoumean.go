package engine

import (
	"context"
	"sort"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 見つからない名前に近い名前を示す。エージェントは名前を推して聞く（古い版の名前、
// 綴りの誤り、前の __ の有無）。「呼び出し元が無い」と「そんな名前は無い」を分けないと、
// 綴りの誤りが「使われていない関数」に読める。

const (
	suggestMax       = 5
	suggestScanNames = 20000 // 頭の文字ごとに読む名前の上限
)

// closeNames は name に近い名前（綴りの近さ、前の _ の違い、片方がもう片方を含む）を、
// 近い順に limitN 個まで返す。候補は from が渡されればその中から、無ければ名前の順に
// 並んだ tags から name の頭の 3 文字で引く（全件は読まない）。
func (e *Engine) closeNames(name string, from []string, limitN int) []string {
	if len(name) < 2 {
		return nil
	}
	bare := strings.TrimLeft(name, "_")
	var prefixes []string
	addPrefix := func(p string) {
		if len(p) > 3+strings.Count(p[:min(len(p), 2)], "_") {
			p = p[:3+strings.Count(p[:min(len(p), 2)], "_")]
		}
		for _, q := range prefixes {
			if q == p {
				return
			}
		}
		if p != "" {
			prefixes = append(prefixes, p)
		}
	}
	addPrefix(name)
	if bare != "" {
		addPrefix(bare)
		addPrefix("_" + bare)
		addPrefix("__" + bare)
	}
	seen := map[string]bool{name: true}
	var cands []string
	add := func(c string) {
		if !seen[c] {
			seen[c] = true
			cands = append(cands, c)
		}
	}
	if from != nil {
		for _, p := range prefixes {
			i := sort.SearchStrings(from, p)
			for n := 0; i < len(from) && strings.HasPrefix(from[i], p) && n < suggestScanNames; i, n = i+1, n+1 {
				add(from[i])
			}
		}
	} else {
		for _, p := range prefixes {
			ns, _ := search.CtagsNamesWithPrefix(e.Root, p, suggestScanNames)
			for _, c := range ns {
				add(c)
			}
		}
	}
	type scored struct {
		name string
		d    int
	}
	var out []scored
	low := strings.ToLower(name)
	lowBare := strings.TrimLeft(low, "_")
	limit := max(1, len(bare)/3)
	for _, c := range cands {
		lc := strings.ToLower(c)
		lcBare := strings.TrimLeft(lc, "_")
		d := editDistance(low, lc, limit+2)
		switch {
		case lcBare == lowBare:
			d = 0 // 前の _ の違いだけ
		case d <= limit:
		case len(lowBare) >= 4 && (strings.Contains(lcBare, lowBare) || strings.Contains(lowBare, lcBare) && len(lcBare)*3 >= len(lowBare)*2):
			// 片方がもう片方を含む（rx_pars と rx_parse_header）。綴りの近さより後ろ
			d = limit + 1 + abs(len(lc)-len(low))/4
		default:
			continue
		}
		out = append(out, scored{c, d})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].d != out[j].d {
			return out[i].d < out[j].d
		}
		if li, lj := abs(len(out[i].name)-len(name)), abs(len(out[j].name)-len(name)); li != lj {
			return li < lj
		}
		return out[i].name < out[j].name
	})
	var names []string
	for _, s := range out {
		if len(names) == limitN {
			break
		}
		names = append(names, s.name)
	}
	return names
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// editDistance は a と b の編集距離（隣り合う 2 文字の入れ替えも 1 と数える: setpu と setup）。
// 長さの差が bound を超えれば、計算せずに bound+1 を返す。
func editDistance(a, b string, bound int) int {
	if abs(len(a)-len(b)) > bound {
		return bound + 1
	}
	pp := make([]int, len(b)+1)
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				cur[j] = min(cur[j], pp[j-2]+1)
			}
		}
		pp, prev, cur = prev, cur, pp
	}
	return prev[len(b)]
}

// unknownNameHint は、索引に定義の無い名前 name について「その名前の記号は無い」と
// 近い名前を述べる。what は名前の種類（"symbol"、"struct or union"、"macro"）。
// 索引が古いときは、後から足された名前かもしれないことも添える。
func (e *Engine) unknownNameHint(name, what string, from []string) string {
	h := "no " + what + " named '" + name + "' in the index"
	if c := e.closeNames(name, from, suggestMax); len(c) > 0 {
		h += "; close names: " + strings.Join(c, ", ")
	}
	if e.IndexStale() {
		h += " (the index is older than some sources: if it was added since, run `ctrail index --update`)"
	}
	return h
}

// knownName は name に索引（ctags か gtags）の定義があるか。索引が無ければ true
// （無いと言い切れない）。
func (e *Engine) knownName(ctx context.Context, name string) bool {
	if !reIdent.MatchString(name) || !(search.CtagsIndexed(e.Root) || search.GtagsIndexed(e.Root)) {
		return true
	}
	return len(e.indexDefs(ctx, name)) > 0
}

// typeNames は ctags の型の名前（struct / union / enum / typedef、名前の順）。
// 表がまだ読めていなければ nil。
func (e *Engine) typeNames() []string {
	st := search.CtagsMacroWait(e.Root, macroWaitBudget)
	if !st.Ready {
		return nil
	}
	return st.Symbols.Types
}

// macroNames は ctags の #define と enum の値の名前（名前の順）。読めていなければ nil。
func (e *Engine) macroNames() []string {
	st := search.CtagsMacroWait(e.Root, macroWaitBudget)
	if !st.Ready {
		return nil
	}
	return st.Symbols.Macros
}

// unknownSymbol は、name が索引（ctags か gtags）のどこにも定義されていなければ、
// そのことと近い名前を述べるヒントを返す。定義があれば "" を返す。答えが空になった
// ときだけ呼ぶ（索引を 1 回引く）。
func (e *Engine) unknownSymbol(ctx context.Context, name string) string {
	if e.knownName(ctx, name) {
		return ""
	}
	return e.unknownNameHint(name, "symbol", nil)
}
