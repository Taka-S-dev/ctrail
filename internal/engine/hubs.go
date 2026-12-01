package engine

import (
	"context"
	"sort"
	"strconv"
	"time"
)

// ---- hubs ----

// 範囲の中でよく呼ばれる関数（呼び出し元の関数の数）と、多くを呼ぶ関数（呼び出し先の
// 関数の数）。どこから読み始めるか、変えると広く響くのはどれか、の目安。数えるのは
// 範囲の中の呼び出しのグラフ（callgraph.go）の辺なので、範囲の外からの呼び出しは
// 入らない。範囲の中で #define したラッパーマクロ越しの呼び出しは、マクロの本体が呼ぶ関数への
// 呼び出しとして数える（__ext4_new_inode はマクロ ext4_new_inode からしか呼ばれない）。
// spin_lock や memcpy のような汎用品は数えない。

// HubFunc は順位の1行。
type HubFunc struct {
	Func    string `json:"func"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Callers int    `json:"callers"` // 呼んでいる関数の数（自分は除く）
	Callees int    `json:"callees"` // 呼んでいる先の関数の数（自分は除く）
}

type HubsResult struct {
	Scope     string    `json:"scope"`
	Files     int       `json:"files"`
	Funcs     int       `json:"funcs"`
	ByCallers []HubFunc `json:"by_callers"`
	ByCallees []HubFunc `json:"by_callees"`
	// Trivial は汎用品として順位から外した関数の数
	Trivial   int    `json:"trivial,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Elapsed   string `json:"elapsed,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

const hubsDefaultTop = 20

// Hubs は scope（ディレクトリかファイル。空なら root）の中の関数を、呼び出し元の数と
// 呼び出し先の数で並べる。top は各一覧の行数。
func (e *Engine) Hubs(ctx context.Context, scope string, top int) (HubsResult, error) {
	t0 := time.Now()
	if top <= 0 {
		top = hubsDefaultTop
	}
	g, err := e.buildCallGraph(ctx, scope)
	if err != nil {
		return HubsResult{}, err
	}
	res := HubsResult{Scope: g.scope, Files: g.files, Funcs: len(g.funcs), Truncated: g.truncated, ByCallers: []HubFunc{}, ByCallees: []HubFunc{}}
	fanIn := make([]int, len(g.funcs))
	fanOut := make([]int, len(g.funcs))
	for i, cs := range g.calls {
		for _, c := range cs {
			if c.to == i {
				continue
			}
			// calls は行き先ごとに 1 つなので、これで呼び出し元・先の関数の数になる
			fanOut[i]++
			fanIn[c.to]++
		}
	}
	keys := g.graphKeys()
	var rows []HubFunc
	for i, f := range g.funcs {
		if likelyTrivial(f.Name, f.File) {
			res.Trivial++
			continue
		}
		rows = append(rows, HubFunc{Func: keys[i], File: f.File, Line: f.Line, Callers: fanIn[i], Callees: fanOut[i]})
	}
	pick := func(score func(HubFunc) int) []HubFunc {
		sorted := append([]HubFunc(nil), rows...)
		sort.SliceStable(sorted, func(i, j int) bool {
			a, b := score(sorted[i]), score(sorted[j])
			if a != b {
				return a > b
			}
			if sorted[i].Func != sorted[j].Func {
				return sorted[i].Func < sorted[j].Func
			}
			return sorted[i].File < sorted[j].File
		})
		out := []HubFunc{}
		for _, r := range sorted {
			if len(out) == top || score(r) == 0 {
				break
			}
			out = append(out, r)
		}
		return out
	}
	res.ByCallers = pick(func(h HubFunc) int { return h.Callers })
	res.ByCallees = pick(func(h HubFunc) int { return h.Callees })
	res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
	res.Hint = "counts are distinct functions defined under " + res.Scope + " (direct calls, and calls through function-like macros defined in the scope that call the function; no function pointers, nothing from outside the scope); `callers NAME` lists them"
	if res.Truncated {
		res.Hint = "stopped early (" + strconv.Itoa(graphMaxFiles) + " files, " + strconv.Itoa(graphMaxFuncs) + " functions or 30s), so the counts are lower bounds; pass a smaller directory. " + res.Hint
	}
	return res, nil
}

// HubHeader はヘッダーの順位の1行。
type HubHeader struct {
	File string `json:"file"`
	// Direct は直接 #include している翻訳単位（.c など）の数、Sources は
	// ほかのヘッダーを通して取り込むものも含めた数（変えるとコンパイルし直しになる数）
	Direct  int `json:"direct"`
	Sources int `json:"sources"`
}

type HeaderHubsResult struct {
	Scope   string      `json:"scope"`
	Sources int         `json:"sources"` // 範囲の中の翻訳単位の数
	Headers []HubHeader `json:"headers"`
	// Total は範囲の翻訳単位から取り込まれるヘッダーの数（Headers は上限まで）
	Total     int    `json:"total"`
	Truncated bool   `json:"truncated,omitempty"`
	Elapsed   string `json:"elapsed,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

// HeaderHubs は、scope の中の翻訳単位（.c など）の多くが取り込むヘッダーを並べる。
// ヘッダーは範囲の外にあってもよい（src/backend を範囲にすると src/include のヘッダーが並ぶ）。
// #include はツリーの中で解決できるものだけを辿り、#if は評価しない。
func (e *Engine) HeaderHubs(ctx context.Context, scope string, top int) (HeaderHubsResult, error) {
	t0 := time.Now()
	if top <= 0 {
		top = hubsDefaultTop
	}
	rel, files, capped, err := e.scopeFiles(scope)
	if err != nil {
		return HeaderHubsResult{}, err
	}
	res := HeaderHubsResult{Scope: rel, Truncated: capped, Headers: []HubHeader{}}
	var srcs []string
	for _, f := range files {
		if isUnitFile(f) {
			srcs = append(srcs, f)
		}
	}
	res.Sources = len(srcs)
	ig := e.includeGraph(ctx, srcs, &res.Truncated)
	direct := make([]int, len(ig.files))
	reached := make([]int, len(ig.files))
	mark := make([]int, len(ig.files)) // 何番目の翻訳単位から届いたか（+1）
	for si, f := range srcs {
		s, ok := ig.index[e.Rel(f)]
		if !ok {
			continue
		}
		for _, ed := range ig.out[s] {
			if !ig.sources[ed.to] {
				direct[ed.to]++
			}
		}
		stack := []int{s}
		mark[s] = si + 1
		for len(stack) > 0 {
			v := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, ed := range ig.out[v] {
				if mark[ed.to] == si+1 {
					continue
				}
				mark[ed.to] = si + 1
				if !ig.sources[ed.to] {
					reached[ed.to]++
				}
				stack = append(stack, ed.to)
			}
		}
	}
	var rows []HubHeader
	for i, f := range ig.files {
		if ig.sources[i] || reached[i] == 0 {
			continue
		}
		rows = append(rows, HubHeader{File: f, Direct: direct[i], Sources: reached[i]})
	}
	res.Total = len(rows)
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Sources != rows[j].Sources {
			return rows[i].Sources > rows[j].Sources
		}
		if rows[i].Direct != rows[j].Direct {
			return rows[i].Direct > rows[j].Direct
		}
		return rows[i].File < rows[j].File
	})
	if len(rows) > top {
		rows = rows[:top]
	}
	res.Headers = append(res.Headers, rows...)
	res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
	res.Hint = "counted over the " + strconv.Itoa(res.Sources) + " source files under " + rel + "; only #includes that resolve inside the tree are followed, and #if is not evaluated; `includers FILE` lists them"
	if res.Truncated {
		res.Hint = "stopped early (file count or 30s), so the counts are lower bounds; pass a smaller directory. " + res.Hint
	}
	return res, nil
}
