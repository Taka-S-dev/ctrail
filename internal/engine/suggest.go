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

// suggestBudget は近い名前を引くのにかける時間の上限（件数の上限 suggestMax は didyoumean.go）。
const suggestBudget = 2 * time.Second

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
		lw, lc := strings.ToLower(word), strings.ToLower(c)
		d := editDistance(lw, lc, len(lw)+len(lc))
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
