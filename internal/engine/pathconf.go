package engine

import (
	"context"
	"fmt"
	"strings"
)

// 経路は一番弱い段より確かにはならない。段ごとに「次の関数の定義が確かに決まるか」を
// 見て、経路全体の確かさを一番弱い段で示す（どの段が弱いかも言う）。確かさは呼び出しの
// 行き先の定義の絞れ方で、実行時にその呼び出しまで届くか（条件・ビルドの設定）ではない。
//
//   - high: 次の関数の定義が1つの外部リンケージ、またはリンケージ（static）と取り込みで決まる
//   - medium: 定義が複数あって近さで選んだ、ヘッダーの static の取り込みが確かめられない、
//     関数ポインタを通る
//   - low: 次の関数の定義が索引に無い（マクロ、ツリーの外）、関数ポインタのメンバーを
//     型を確かめずに名前だけでつないだ、経路の 2 つの呼び出しが同じマクロの #if X と
//     #if !X の中にある（同じ設定では両方はコンパイルされない）
//
// 経路は呼び出しの構造をつないだもので、実行できることの証明ではない。条件の矛盾は、
// 同じ名前の単純な形（X、!X、defined(X)）どうしの明白なものだけを見る。

// rankPath は経路の各段に確かさを付け、一番弱い段を経路の確かさにする。
func (e *Engine) rankPath(ctx context.Context, r PathResult) PathResult {
	if !r.Found || len(r.Path) < 2 {
		return r
	}
	order := map[string]int{"high": 2, "medium": 1, "low": 0}
	r.Confidence, r.Weakest = "high", 0
	for i := 0; i+1 < len(r.Path); i++ {
		s, next := r.Path[i], r.Path[i+1]
		conf, why := "high", ""
		l := e.linkageOf(ctx, next.Func)
		switch {
		case len(l.defs) == 0:
			conf, why = "low", "no function definition of "+next.Func+" in the index (a macro, or outside the tree)"
		default:
			if _, sure, w := e.reachesWhy(ctx, l, s.File); !sure {
				conf, why = "medium", next.Func+": "+w
			}
		}
		if strings.HasPrefix(s.Via, viaCallback) {
			// ツリーの外の関数に渡しているだけ。外の関数がそれを呼ぶかは読めない
			out := strings.TrimPrefix(s.Via, viaCallback)
			v := next.Func + " is passed to " + out + ", which is not defined in the tree; it is assumed to call it back"
			conf, why = "low", joinWhy(v, why)
		} else if s.untyped {
			v := "the type holding " + s.Via + " is not known on one side; it was joined by the member name alone"
			conf, why = "low", joinWhy(v, why)
		} else if s.Via != "" {
			v := ""
			switch {
			case s.Via == "pointer":
				v = next.Func + " is stored or passed here as a function pointer and called later through it"
			case strings.HasPrefix(s.Via, "table "):
				v = next.Func + " sits in the table " + strings.TrimPrefix(s.Via, "table ") + " and is called through it"
			default:
				v = "called through the function pointer " + s.Via + "; " + next.Func + " is one of the functions put into it"
			}
			if conf == "high" {
				conf, why = "medium", v
			} else {
				why = v + "; " + why
			}
		}
		if c := condConflict(r.Path[:i], s); c != "" {
			conf, why = "low", joinWhy(c, why)
		}
		r.Path[i].Confidence, r.Path[i].Why = conf, why
		if order[conf] < order[r.Confidence] {
			r.Confidence, r.Weakest = conf, i+1
		}
	}
	return r
}

func joinWhy(a, b string) string {
	if b == "" {
		return a
	}
	return a + "; " + b
}

// condConflict は、段 s の呼び出しを囲む #if の単純な条件が、前の段の呼び出しの条件と
// 明白に食い違う（片方が X、もう片方が !X）なら、その説明を返す。
func condConflict(before []Step, s Step) string {
	if s.Cond == nil {
		return ""
	}
	cur := condLiterals(s.Cond.If)
	if len(cur) == 0 {
		return ""
	}
	for j := len(before) - 1; j >= 0; j-- {
		p := before[j]
		if p.Cond == nil {
			continue
		}
		for name, want := range condLiterals(p.Cond.If) {
			if got, ok := cur[name]; ok && got != want {
				return fmt.Sprintf("this call is under #if %s, but the call in %s (%s:%d) is under #if %s; one setting of %s likely cannot build both",
					litText(name, got), p.Func, p.File, p.CallLine, litText(name, want), name)
			}
		}
	}
	return ""
}

func litText(name string, on bool) string {
	if on {
		return name
	}
	return "!" + name
}

// condLiterals は条件の並びのうち単純な形（X、!X、defined(X)、!defined(X)。&& でつないだ
// ものは 1 つずつ。#else は入る条件で）を、名前 → 真であることが要るか、にする。#elif や || を含むものは見ない。
func condLiterals(conds []string) map[string]bool {
	out := map[string]bool{}
	for _, c := range condParts(conds) {
		if strings.Contains(c, "||") || strings.HasPrefix(c, "else ") || strings.HasPrefix(c, "elif ") {
			continue
		}
		for _, part := range strings.Split(c, "&&") {
			m := reSimpleCond.FindStringSubmatch(strings.TrimSpace(part))
			if m == nil {
				continue
			}
			out[m[2]+m[3]+m[4]] = m[1] != "!"
		}
	}
	return out
}
