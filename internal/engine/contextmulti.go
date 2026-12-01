package engine

import (
	"context"
	"errors"
	"sync"
)

// contextmulti.go は context に名前をいくつも渡したとき: 名前ごとの context と、続く 2 つの
// 名前をつなぐ呼び出しの経路（path、見つからなければ逆向きも）を 1 つの答えにする。
// 不具合の問いはたいてい 3〜4 個の関数（ログを出す所、ハンドラー、パーサー）を名指しするので、
// context を何度も呼んで path を足す往復を 1 回にする。中身は context と path のまま。

const (
	contextManyMax   = 5 // 一度に読む関数の数
	contextManyDepth = 4 // 名前の間の経路を探す深さ
)

// ContextLink は続く 2 つの名前の間の経路（From が To を呼ぶ向き。逆向きで見つかれば Reversed）。
type ContextLink struct {
	From     string     `json:"from"`
	To       string     `json:"to"`
	Reversed bool       `json:"reversed,omitempty"`
	Path     PathResult `json:"path"`
	Err      string     `json:"error,omitempty"`
}

// ContextManyResult は context A B C の答え。
type ContextManyResult struct {
	Links    []ContextLink   `json:"links"`
	Contexts []ContextResult `json:"contexts"`
	Errors   []string        `json:"errors,omitempty"` // 名前ごとの context が引けなかった理由
	Hint     string          `json:"hint,omitempty"`
}

// ContextMany は names それぞれの context と、続く 2 つの名前の間の呼び出しの経路を返す。
func (e *Engine) ContextMany(ctx context.Context, names []string) (ContextManyResult, error) {
	res := ContextManyResult{Links: []ContextLink{}, Contexts: []ContextResult{}}
	if len(names) == 0 {
		return res, errors.New("pass one or more function names")
	}
	if len(names) > contextManyMax {
		res.Hint = "only the first 5 names were read; ask again for the rest"
		names = names[:contextManyMax]
	}
	ctxs := make([]ContextResult, len(names))
	errs := make([]error, len(names))
	links := make([]ContextLink, len(names)-1)
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func(i int, n string) {
			defer wg.Done()
			ctxs[i], errs[i] = e.Context(ctx, n, "", 0)
		}(i, n)
	}
	for i := 0; i+1 < len(names); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			links[i] = e.linkNames(ctx, names[i], names[i+1])
		}(i)
	}
	wg.Wait()
	for i := range names {
		if errs[i] != nil {
			res.Errors = append(res.Errors, names[i]+": "+errs[i].Error())
			continue
		}
		res.Contexts = append(res.Contexts, ctxs[i])
	}
	res.Links = append(res.Links, links...)
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	return res, nil
}

// linkNames は a から b への経路を探し、無ければ b から a へを探す。
func (e *Engine) linkNames(ctx context.Context, a, b string) ContextLink {
	l := ContextLink{From: a, To: b}
	p, err := e.Path(ctx, a, b, contextManyDepth, "")
	if err != nil {
		l.Err = err.Error()
		return l
	}
	l.Path = p
	if p.Found {
		return l
	}
	if r, err := e.Path(ctx, b, a, contextManyDepth, ""); err == nil && r.Found {
		l.From, l.To, l.Reversed, l.Path = b, a, true, r
	}
	return l
}
