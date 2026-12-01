package engine

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- cycles ----

// 再帰（自分を呼ぶ関数、互いに呼び合う関数の組）と、#include の循環。範囲の中の
// 呼び出しのグラフ（callgraph.go）を強連結成分に分け、2 つ以上の関数を含む成分と、
// 自分を呼ぶ関数を返す。成分ごとに、1 周する呼び出しの並びを 1 本と、成分の中の
// 呼び出しを行付きで添える。

// CycleNode は循環に入っている関数（#include の循環ならファイル）1つ。
type CycleNode struct {
	Name string `json:"name"`           // 同じ名前が範囲に複数あれば name@file
	File string `json:"file,omitempty"` // 関数の定義のファイル
	Line int    `json:"line,omitempty"`
}

// CycleEdge は循環の中の呼び出し（#include）1つ。File と Line はその行。
type CycleEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text,omitempty"`
}

// Cycle は強連結成分1つ。
type Cycle struct {
	Size  int         `json:"size"`
	Nodes []CycleNode `json:"nodes"` // 上限まで
	// Loop は Nodes[0] から出て Nodes[0] に戻る、一番短い呼び出しの並び
	Loop []CycleEdge `json:"loop"`
	// Edges は成分の中の呼び出し（上限まで）。EdgesTotal はその総数
	Edges      []CycleEdge `json:"edges,omitempty"`
	EdgesTotal int         `json:"edges_total"`
}

type CyclesResult struct {
	Scope    string  `json:"scope"`
	Includes bool    `json:"includes,omitempty"` // #include の循環
	Files    int     `json:"files"`
	Nodes    int     `json:"nodes"` // グラフの関数（ファイル）の数
	Edges    int     `json:"edges"`
	Cycles   []Cycle `json:"cycles"`
	// Total は見つけた循環の数（Cycles は上限まで）。Self はそのうち自分を呼ぶだけの関数
	Total     int    `json:"total"`
	Self      int    `json:"self"`
	Truncated bool   `json:"truncated,omitempty"`
	Elapsed   string `json:"elapsed,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

const (
	cyclesMax      = 100 // 返す循環の数
	cycleNodesMax  = 60  // 1 つの循環に並べる関数の数
	cycleEdgesMax  = 80  // 1 つの循環に並べる呼び出しの数
	includeMaxFile = 30000
)

// sccs は n 個の頂点のグラフを強連結成分に分ける（Tarjan）。再帰は深いグラフで
// スタックを食うので、自前のスタックで回す。
func sccs(n int, adj func(int) []int) [][]int {
	index := make([]int, n)
	low := make([]int, n)
	onStack := make([]bool, n)
	for i := range index {
		index[i] = -1
	}
	var stack []int
	var out [][]int
	counter := 0
	type frame struct{ v, next int }
	for root := 0; root < n; root++ {
		if index[root] >= 0 {
			continue
		}
		call := []frame{{v: root}}
		index[root], low[root] = counter, counter
		counter++
		stack = append(stack, root)
		onStack[root] = true
		for len(call) > 0 {
			top := &call[len(call)-1]
			v := top.v
			succ := adj(v)
			if top.next < len(succ) {
				w := succ[top.next]
				top.next++
				switch {
				case index[w] < 0:
					index[w], low[w] = counter, counter
					counter++
					stack = append(stack, w)
					onStack[w] = true
					call = append(call, frame{v: w})
				case onStack[w]:
					low[v] = min(low[v], index[w])
				}
				continue
			}
			if low[v] == index[v] {
				var comp []int
				for {
					w := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					onStack[w] = false
					comp = append(comp, w)
					if w == v {
						break
					}
				}
				out = append(out, comp)
			}
			call = call[:len(call)-1]
			if len(call) > 0 {
				p := call[len(call)-1].v
				low[p] = min(low[p], low[v])
			}
		}
	}
	return out
}

// gEdge は cycles が扱うグラフの辺（行き先と、その行）。
type gEdge struct {
	to   int
	file string
	line int
	text string
}

// cyclesOf は辺の表から循環を組み立てる。keep は報告する成分か（範囲の外だけの循環を外す）。
func cyclesOf(nodes []CycleNode, out [][]gEdge, keep func([]int) bool) (cycles []Cycle, total, self int) {
	adj := func(v int) []int {
		ts := make([]int, len(out[v]))
		for i, ed := range out[v] {
			ts[i] = ed.to
		}
		return ts
	}
	for _, comp := range sccs(len(nodes), adj) {
		if len(comp) == 1 {
			v := comp[0]
			loops := false
			for _, ed := range out[v] {
				if ed.to == v {
					loops = true
				}
			}
			if !loops {
				continue
			}
		}
		if keep != nil && !keep(comp) {
			continue
		}
		total++
		if len(comp) == 1 {
			self++
		}
		sort.Slice(comp, func(i, j int) bool {
			a, b := nodes[comp[i]], nodes[comp[j]]
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			return a.File < b.File
		})
		in := map[int]bool{}
		for _, v := range comp {
			in[v] = true
		}
		c := Cycle{Size: len(comp)}
		for i, v := range comp {
			if i == cycleNodesMax {
				break
			}
			c.Nodes = append(c.Nodes, nodes[v])
		}
		edge := func(v int, ed gEdge) CycleEdge {
			return CycleEdge{From: nodes[v].Name, To: nodes[ed.to].Name, File: ed.file, Line: ed.line, Text: ed.text}
		}
		for _, v := range comp {
			for _, ed := range out[v] {
				if !in[ed.to] {
					continue
				}
				c.EdgesTotal++
				if len(c.Edges) < cycleEdgesMax {
					c.Edges = append(c.Edges, edge(v, ed))
				}
			}
		}
		// 一番短い 1 周: comp[0] から成分の中だけを幅優先で辿り、comp[0] に戻る辺を探す
		start := comp[0]
		prev := map[int][2]int{} // 頂点 → (前の頂点, その辺の添字)
		queue := []int{start}
		seen := map[int]bool{start: true}
		var last [2]int
		found := false
		for len(queue) > 0 && !found {
			v := queue[0]
			queue = queue[1:]
			for k, ed := range out[v] {
				if ed.to == start {
					last, found = [2]int{v, k}, true
					break
				}
				if in[ed.to] && !seen[ed.to] {
					seen[ed.to] = true
					prev[ed.to] = [2]int{v, k}
					queue = append(queue, ed.to)
				}
			}
		}
		if found {
			var loop []CycleEdge
			for at := last; ; {
				v, k := at[0], at[1]
				loop = append([]CycleEdge{edge(v, out[v][k])}, loop...)
				if v == start {
					break
				}
				at = prev[v]
			}
			c.Loop = loop
		}
		cycles = append(cycles, c)
	}
	sort.SliceStable(cycles, func(i, j int) bool {
		if cycles[i].Size != cycles[j].Size {
			return cycles[i].Size > cycles[j].Size
		}
		a, b := cycles[i].Nodes[0], cycles[j].Nodes[0]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Name < b.Name
	})
	if len(cycles) > cyclesMax {
		cycles = cycles[:cyclesMax]
	}
	return cycles, total, self
}

// Cycles は scope（ディレクトリかファイル。空なら root）の中の再帰を探す。
func (e *Engine) Cycles(ctx context.Context, scope string) (CyclesResult, error) {
	t0 := time.Now()
	g, err := e.buildCallGraph(ctx, scope)
	if err != nil {
		return CyclesResult{}, err
	}
	res := CyclesResult{Scope: g.scope, Files: g.files, Nodes: len(g.funcs), Truncated: g.truncated}
	keys := g.graphKeys()
	nodes := make([]CycleNode, len(g.funcs))
	for i, f := range g.funcs {
		nodes[i] = CycleNode{Name: keys[i], File: f.File, Line: f.Line}
	}
	out := make([][]gEdge, len(g.funcs))
	for i, cs := range g.calls {
		for _, c := range cs {
			if c.via != "" {
				continue // ラッパーマクロ越しの辺は数えない（hubs だけが使う）
			}
			out[i] = append(out[i], gEdge{to: c.to, file: g.funcs[i].File, line: c.callLine, text: c.text})
			res.Edges++
		}
	}
	res.Cycles, res.Total, res.Self = cyclesOf(nodes, out, nil)
	if res.Cycles == nil {
		res.Cycles = []Cycle{}
	}
	res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
	switch {
	case res.Truncated:
		res.Hint = "stopped early (" + strconv.Itoa(graphMaxFiles) + " files, " + strconv.Itoa(graphMaxFuncs) + " functions or 30s), so cycles through the unread part are missing; pass a smaller directory"
	case res.Total == 0:
		res.Hint = "no recursion among the direct calls under " + res.Scope + "; calls through function pointers and calls made by macros are not edges, and functions outside the scope are left out"
	default:
		res.Hint = "only direct calls between functions defined under " + res.Scope + " are edges (no function pointers, no macros); path F F shows one loop through a function across the whole tree"
	}
	if len(res.Cycles) < res.Total {
		res.Hint = "showing the " + strconv.Itoa(len(res.Cycles)) + " largest of " + strconv.Itoa(res.Total) + " cycles; " + res.Hint
	}
	return res, nil
}

var reIncludeLine = regexp.MustCompile(`^\s*#\s*include\s*["<]([^">]+)[">]`)

// IncludeCycles は scope の中のファイルから辿れる #include の循環を探す。ツリーの中で
// 解決できる #include を範囲の外のヘッダーまで辿り、範囲の中のファイルを含む循環を返す。
// #if は評価しないので、条件で片方だけが取り込まれる組も循環に数える。
func (e *Engine) IncludeCycles(ctx context.Context, scope string) (CyclesResult, error) {
	t0 := time.Now()
	rel, files, capped, err := e.scopeFiles(scope)
	if err != nil {
		return CyclesResult{}, err
	}
	res := CyclesResult{Scope: rel, Includes: true, Files: len(files), Truncated: capped}
	ig := e.includeGraph(ctx, files, &res.Truncated)
	inScope := map[int]bool{}
	for _, f := range files {
		if i, ok := ig.index[e.Rel(f)]; ok {
			inScope[i] = true
		}
	}
	nodes := make([]CycleNode, len(ig.files))
	for i, f := range ig.files {
		nodes[i] = CycleNode{Name: f}
	}
	res.Nodes = len(nodes)
	for _, es := range ig.out {
		res.Edges += len(es)
	}
	keep := func(comp []int) bool {
		for _, v := range comp {
			if inScope[v] {
				return true
			}
		}
		return false
	}
	res.Cycles, res.Total, res.Self = cyclesOf(nodes, ig.out, keep)
	if res.Cycles == nil {
		res.Cycles = []Cycle{}
	}
	res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
	switch {
	case res.Truncated:
		res.Hint = "stopped early (file count or 30s), so this is partial; pass a smaller directory"
	case res.Total == 0:
		res.Hint = "no #include cycle among the files reached from " + rel + " (only #includes that resolve inside the tree; #if is not evaluated)"
	default:
		res.Hint = "an include guard or #pragma once usually makes such a cycle harmless, but then the order of the #includes decides which declarations each file sees; #if around an #include is not evaluated"
	}
	return res, nil
}

// includeGraph は files と、そこから辿れるツリーの中のファイルの #include の表。
type includeGraph struct {
	files []string // root からの相対
	index map[string]int
	out   [][]gEdge
	// sources は .c などの翻訳単位か（files と同じ添字）
	sources []bool
}

func (e *Engine) includeGraph(ctx context.Context, files []string, truncated *bool) includeGraph {
	ig := includeGraph{index: map[string]int{}}
	deadline := time.Now().Add(graphBudget)
	add := func(rel string) int {
		if i, ok := ig.index[rel]; ok {
			return i
		}
		ig.index[rel] = len(ig.files)
		ig.files = append(ig.files, rel)
		ig.out = append(ig.out, nil)
		ig.sources = append(ig.sources, isUnitFile(rel))
		return len(ig.files) - 1
	}
	// 段ごとに、まだ読んでいないファイルの #include を並べて読む（Windows では
	// ファイルの有無を確かめる stat が重く、1 本ずつだと postgres で十数秒かかる）
	type read struct {
		edges []gEdge // to は未解決（-1）。toRel に行き先
		toRel []string
	}
	exists := sync.Map{}
	var front []int
	for _, f := range files {
		front = append(front, add(e.Rel(f)))
	}
	done := map[int]bool{}
	for len(front) > 0 {
		var batch []int
		for _, v := range front {
			if !done[v] {
				done[v] = true
				batch = append(batch, v)
			}
		}
		if len(ig.files) > includeMaxFile {
			*truncated = true
			break
		}
		got := make([]read, len(batch))
		parallel(len(batch), func(i int) bool {
			if ctx.Err() != nil || time.Now().After(deadline) {
				return false
			}
			from := ig.files[batch[i]]
			nodes, err := search.GetFileIncludes(e.Abs(from), e.Root)
			if err != nil {
				return true
			}
			lines, _ := search.CachedLines(e.Abs(from))
			code := search.CodeLines(lines)
			var r read
			for _, n := range nodes {
				to := filepath.ToSlash(n.ID)
				// "..." は見つからなくても名前のまま返ってくる。ツリーに無いものは外す
				ok, seen := exists.Load(to)
				if !seen {
					// 取り込み先は信用できない入力。ツリーの外・UNC・リンクで外に出るものは触らない
					found := false
					if abs, inTree := search.TreeFilePath(e.Root, to); inTree {
						_, err := os.Stat(abs)
						found = err == nil
					}
					ok = found
					exists.Store(to, ok)
				}
				if !ok.(bool) {
					continue
				}
				ln, text := includeLineOf(lines, code, to)
				// コメントの中の `#include <x.h>`（使い方の例）は取り込みではない
				if ln == 0 {
					continue
				}
				// <string.h> は名前の末尾でツリーの中のファイルに当たることがある（Linux の
				// include/uapi/linux/string.h 自身）。自分を <名前だけ> で取り込むのはシステムのもの
				if to == from && strings.Contains(text, "<") && !strings.Contains(reIncludeLine.FindStringSubmatch(text)[1], "/") {
					continue
				}
				r.edges = append(r.edges, gEdge{to: -1, file: from, line: ln, text: text})
				r.toRel = append(r.toRel, to)
			}
			got[i] = r
			return true
		}, func() { *truncated = true })
		var next []int
		for i, v := range batch {
			for k, ed := range got[i].edges {
				w := add(got[i].toRel[k])
				ed.to = w
				ig.out[v] = append(ig.out[v], ed)
				if !done[w] {
					next = append(next, w)
				}
			}
		}
		front = next
	}
	return ig
}

// includeLineOf は to を取り込んでいる #include の行（見つからなければ 0）。code は
// lines のコードだけの行で、コメントの中の #include を外すのに使う（"..." は文字列として
// 消えるので、行の中身は lines から読む）。
func includeLineOf(lines, code []string, to string) (int, string) {
	for i, l := range lines {
		m := reIncludeLine.FindStringSubmatch(l)
		if m == nil || i >= len(code) || !strings.Contains(code[i], "include") {
			continue
		}
		inc := m[1]
		for strings.HasPrefix(inc, "../") || strings.HasPrefix(inc, "./") {
			inc = inc[strings.Index(inc, "/")+1:]
		}
		if sameFile(to, inc) {
			return i + 1, strings.TrimSpace(l)
		}
	}
	return 0, ""
}
