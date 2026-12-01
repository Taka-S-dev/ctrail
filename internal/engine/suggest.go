package engine

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 無い名前を聞かれたときの「近い名前」。索引を全部たどるような重い探し方はせず、
// 名前の芯（前後の _ と数字を落としたもの）を含む名前を ctags の表から少しだけ引き、
// 綴りの近い順に並べる。

const (
	suggestMax    = 5
	suggestBudget = 2 * time.Second
)

// closeNames は cands のうち word に近いものを、近い順に最大 suggestMax 件返す。
// 近いとは、綴りの違い（編集距離）が名前の長さの 1/3 以下か、芯が同じこと。
func closeNames(word string, cands []string) []string {
	core := nameCore(word)
	type scored struct {
		name string
		d    int
	}
	var out []scored
	seen := map[string]bool{word: true}
	for _, c := range cands {
		if seen[c] {
			continue
		}
		seen[c] = true
		d := editDistance(strings.ToLower(word), strings.ToLower(c))
		if d <= max(2, len(word)/3) || (core != "" && nameCore(c) == core) {
			out = append(out, scored{c, d})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].d != out[j].d {
			return out[i].d < out[j].d
		}
		return out[i].name < out[j].name
	})
	var names []string
	for i, s := range out {
		if i == suggestMax {
			break
		}
		names = append(names, s.name)
	}
	return names
}

// nameCore は前後の _ と末尾の数字を落とした、小文字の名前。
func nameCore(s string) string {
	return strings.ToLower(strings.TrimRight(strings.Trim(s, "_"), "0123456789_"))
}

// editDistance は a と b の編集距離（挿入・削除・置き換え）。
func editDistance(a, b string) int {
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
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// similarSymbols は ctags の表から word に近い名前を引く。芯を含む名前だけを、少しだけ。
func (e *Engine) similarSymbols(ctx context.Context, word string) []string {
	core := strings.Trim(word, "_")
	if len(core) < 3 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, suggestBudget)
	defer cancel()
	// 芯の前半か後半を含む名前（綴りの違いが片側にあっても拾える）
	half := len(core) / 2
	pat := regexp.QuoteMeta(core[:max(half, 3)]) + `|` + regexp.QuoteMeta(core[min(half, len(core)-3):])
	hits, _, err := search.CtagsSearchSymbolNames(ctx, pat, e.Root, "", false, 400, "")
	if err != nil && len(hits) == 0 {
		return nil
	}
	var names []string
	for _, h := range hits {
		names = append(names, h.Name)
	}
	return closeNames(word, names)
}
