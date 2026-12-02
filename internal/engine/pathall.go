package engine

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	pathAllDefault = 3
	pathAllMax     = 10
	// 2 本目以降の探索の回数と時間の上限。1 回の探索は見つからないとき 30 秒まで使うので、
	// 回数だけでなく全体の時間で止める
	pathAllSearches = 12
	pathAllBudget   = 60 * time.Second
)

// PathsResult は path --all の答え。Paths は見つけた順ではなく短い順（同じなら見つけた順）。
type PathsResult struct {
	From  string       `json:"from"`
	To    string       `json:"to"`
	Found bool         `json:"found"`
	Paths []PathResult `json:"paths"`
	// Searches は 2 本目以降を探すのに回した探索の数
	Searches  int    `json:"searches"`
	Truncated bool   `json:"truncated,omitempty"`
	Elapsed   string `json:"elapsed,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

// PathAll は from から to への経路を、途中の関数が違うものを limit 本まで返す。
//
// 1 本目は Path と同じ探索。2 本目からは、見つけた経路の途中の関数を 1 つずつ外して
// 探し直す（外した関数は通らない）。見つかった経路の途中をさらに外す、を幅優先で回し、
// limit 本か、探索の回数・時間の上限で止める。外す関数が経路ごとに違うので、同じ経路は
// 2 度出ない。探索のたびに両端から探し直すので、どれも「その条件で短いもの」になる。
func (e *Engine) PathAll(ctx context.Context, from, to string, maxDepth int, dir string, limit int) (PathsResult, error) {
	// 取り込みの閉包の印は、この問い合わせの中では 1 回だけ確かめる（visibility.go）
	ctx = withVisScope(ctx)
	// 2 本目からの探索は、1 本目と同じ関数ポインタの行き先を何度も引く。控えを共有する
	ctx = withPathCache(ctx)
	t0 := time.Now()
	if limit <= 0 {
		limit = pathAllDefault
	}
	limit = clamp(limit, 1, pathAllMax)
	first, err := e.Path(ctx, from, to, maxDepth, dir)
	if err != nil {
		return PathsResult{}, err
	}
	res := PathsResult{From: first.From, To: first.To, Paths: []PathResult{}, Truncated: first.Truncated}
	if !first.Found {
		res.Paths = append(res.Paths, first)
		res.Hint = first.Hint
		res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
		return res, nil
	}
	res.Found = true
	res.Paths = append(res.Paths, first)
	seenPath := map[string]bool{pathKey(first): true}
	seenAvoid := map[string]bool{}
	var queue [][]string
	// push は経路 p の途中の関数を 1 つずつ、base に足して外す組を並べる
	push := func(base []string, p PathResult) {
		for _, st := range middleHops(p) {
			set := append(append([]string(nil), base...), st)
			sort.Strings(set)
			k := strings.Join(set, "\x00")
			if !seenAvoid[k] {
				seenAvoid[k] = true
				queue = append(queue, set)
			}
		}
	}
	push(nil, first)
	deadline := time.Now().Add(pathAllBudget)
	stopped := ""
	for len(res.Paths) < limit && len(queue) > 0 {
		if ctx.Err() != nil || time.Now().After(deadline) {
			stopped = "time"
			break
		}
		if res.Searches >= pathAllSearches {
			stopped = "searches"
			break
		}
		set := queue[0]
		queue = queue[1:]
		avoid := map[string]bool{}
		for _, n := range set {
			avoid[n] = true
		}
		res.Searches++
		sctx, cancel := context.WithDeadline(ctx, deadline)
		r, err := e.pathAvoiding(sctx, from, to, maxDepth, dir, avoid)
		cancel()
		if err != nil {
			return res, err
		}
		if !r.Found {
			continue
		}
		k := pathKey(r)
		if seenPath[k] {
			continue
		}
		seenPath[k] = true
		res.Paths = append(res.Paths, r)
		push(set, r)
	}
	sort.SliceStable(res.Paths, func(i, j int) bool { return res.Paths[i].Hops < res.Paths[j].Hops })
	res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
	n := strconv.Itoa(len(res.Paths))
	switch {
	case len(res.Paths) >= limit:
		res.Hint = n + " path(s) differing in at least one function; raise --max for more"
	case stopped != "":
		res.Truncated = true
		res.Hint = "found " + n + " path(s) before the search budget ran out (" + strconv.Itoa(res.Searches) + " searches); more may exist; scope it with --dir"
	default:
		res.Hint = "no other path within the depth once a function of the paths above is left out; calls through function pointers or macros it cannot read are not seen"
	}
	return res, nil
}

// middleHops は経路の両端を除いた関数の名前。
func middleHops(p PathResult) []string {
	var out []string
	for i := 1; i+1 < len(p.Path); i++ {
		if f := p.Path[i].Func; f != p.From && f != p.To {
			out = append(out, f)
		}
	}
	return out
}

// pathKey は経路の関数の並び（同じ経路かを比べる）。
func pathKey(p PathResult) string {
	names := make([]string, len(p.Path))
	for i, s := range p.Path {
		names[i] = s.Func
	}
	return strings.Join(names, ">")
}
