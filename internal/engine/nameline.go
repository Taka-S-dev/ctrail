package engine

import "github.com/Taka-S-dev/ctrail/internal/search"

// 関数の行は、どのコマンドでも名前の書かれた行で答える（gtags / ctags と同じ）。
// 内部では関数の範囲の始まり（戻り値の型の行）を使うので、答えを返す直前にそろえる。

// callerNameLines は呼び出し元の木の各行の関数の行を、名前の行にする（表の行はそのまま）。
func (e *Engine) callerNameLines(nodes []CallerNode) {
	for i := range nodes {
		n := &nodes[i]
		if n.Func != "" && !n.Table && n.Line > 0 {
			n.Line = search.NameLine(e.Abs(n.File), n.Line, n.Func)
		}
		e.callerNameLines(n.Callers)
	}
}

// impactNameLines は impact の各段の関数の行を、名前の行にする。
func (e *Engine) impactNameLines(levels []ImpactLevel) {
	for i := range levels {
		for k := range levels[i].Funcs {
			f := &levels[i].Funcs[k]
			if f.Func != "" && !f.Table && f.Line > 0 {
				f.Line = search.NameLine(e.Abs(f.File), f.Line, f.Func)
			}
		}
	}
}
