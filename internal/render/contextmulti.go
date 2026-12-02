package render

import (
	"strings"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// ContextMany は context A B C の答え: 名前をつなぐ経路を先に、続けて関数ごとの context。
func ContextMany(r engine.ContextManyResult) string {
	var b buf
	if len(r.Links) > 0 {
		b.line("== how the functions connect")
		for _, l := range r.Links {
			switch {
			case l.Err != "":
				b.line("%s -> %s: not searched (%s)", l.From, l.To, l.Err)
			case l.Path.Found:
				if l.Reversed {
					b.line("(%s does not reach %s; the other way round:)", l.To, l.From)
				}
				b.WriteString(Path(l.Path))
			default:
				b.line("no path between %s and %s in either direction within %d hop(s)", l.From, l.To, l.Path.Hops)
				for _, x := range l.Path.Boundaries {
					b.line("  %s  %s  ->%s(  %s", x.Func, loc(x.File, x.Line), x.Member, clip(x.Text, 90))
				}
			}
		}
	}
	for _, e := range r.Errors {
		b.line("error: %s", e)
	}
	for _, c := range r.Contexts {
		b.line("")
		b.line("== %s", c.Func)
		b.WriteString(strings.TrimRight(Context(c), "\n"))
		b.line("")
	}
	b.hint(r.Hint)
	return b.String()
}

// ContextManyFit は context A B C の答えを max 文字（0 なら切らない）に収める。後ろから
// 切ると後の関数がまるごと消えるので、経路の段を先に取り、残りを関数ごとに割って、
// それぞれを ContextFit で縮める（本体から縮め、シグネチャ・上位の呼び出し先・呼び出し元を
// 残す）。短い関数が使わなかった分は長い関数へ回す。縮めた関数の名前を終わりに言う。
func ContextManyFit(r engine.ContextManyResult, max int) string {
	full := ContextMany(r)
	n := utf8.RuneCountInString
	if max <= 0 || n(full) <= max || len(r.Contexts) == 0 {
		return full
	}
	var head, tail buf
	only := r
	only.Contexts, only.Hint = nil, ""
	head.WriteString(ContextMany(only))
	tail.hint(r.Hint)
	headText := head.String()
	// 経路の段が長すぎれば、それも 4 分の 1 までに収める（関数の分を残す）
	if n(headText) > max/4 {
		headText = FitAdvice(headText, max/4, "`path A B` shows one path in full")
	}
	sizes := make([]int, len(r.Contexts))
	for i, c := range r.Contexts {
		sizes[i] = n(Context(c))
	}
	room := max - n(headText) - n(tail.String()) - 400
	for _, c := range r.Contexts {
		room -= n(c.Func) + 6 // 見出しの行と空行
	}
	// 水を満たすように割る: 予算に収まる短い関数はそのまま、残りを長い関数で等分する
	share := make([]int, len(r.Contexts))
	left, open := room, len(r.Contexts)
	done := make([]bool, len(r.Contexts))
	for changed := true; changed && open > 0; {
		changed = false
		each := left / open
		for i := range r.Contexts {
			if !done[i] && sizes[i] <= each {
				share[i], done[i] = sizes[i], true
				left -= sizes[i]
				open--
				changed = true
			}
		}
	}
	var shortened []string
	for i := range r.Contexts {
		if !done[i] {
			share[i] = left / open
			if share[i] < MinMaxChars {
				share[i] = MinMaxChars
			}
			shortened = append(shortened, r.Contexts[i].Func)
		}
	}
	draw := func() string {
		var b buf
		b.WriteString(headText)
		for i, c := range r.Contexts {
			b.line("")
			b.line("== %s", c.Func)
			b.WriteString(strings.TrimRight(ContextFit(c, share[i]), "\n"))
			b.line("")
		}
		return b.String()
	}
	body := draw()
	// ContextFit は最小限（シグネチャ、上位の呼び出し）より小さくは縮まない。超えたら、
	// 縮めた関数の予算を超えた分だけ減らして描き直す
	for try := 0; try < 3 && n(body)+n(tail.String())+200 > max && len(shortened) > 0; try++ {
		over := n(body) + n(tail.String()) + 200 - max
		for i := range r.Contexts {
			if !done[i] {
				share[i] -= over/len(shortened) + 1
				if share[i] < MinMaxChars {
					share[i] = MinMaxChars
				}
			}
		}
		body = draw()
	}
	var b buf
	if len(shortened) > 0 {
		// 縮めたことは頭に書く（終わりに書くと、それでも収まらないときに一緒に切られる）
		b.line("shortened to fit the size limit: %s (each keeps its signature, top calls and callers; ask for one name alone to see more)", strings.Join(shortened, ", "))
	}
	b.WriteString(body)
	b.WriteString(tail.String())
	return b.String()
}
