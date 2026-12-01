package engine

import (
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// dropNameCollisions は、name の出現がどれも関数を指していない行（構造体のタグ、メンバーの
// 名前、関数の外での別物の宣言。search.NotFunctionUse）を外す。判定はコメント・文字列を
// 落とした行で行い、読めない行は残す。
//
// 呼び出し元の検索（search.FindRefSites の CallersOnly）は畳む前に同じ判定で外している。
// ここは、それを通らない行（関数ポインタの変数を呼ぶ所など）と、まとめた行の代表の行を見る。
func dropNameCollisions(sites []search.CallSite, name string) []search.CallSite {
	code := map[string][]string{}
	out := sites[:0:0]
	for _, s := range sites {
		cl, ok := code[s.File]
		if !ok {
			if lines, err := search.CachedLines(s.File); err == nil {
				cl = search.CodeLines(lines)
			}
			code[s.File] = cl
		}
		if s.CallLine < 1 || s.CallLine > len(cl) || !search.NotFunctionUse(cl[s.CallLine-1], name, s.Func == "") {
			out = append(out, s)
		}
	}
	return out
}
