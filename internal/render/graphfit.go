package render

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// グラフの行の形（graph.go が書くものだけを読む）。
var (
	// DOT: "id" [...];  と  "a" -> "b" [...];  （id の中の \" は逃がした引用符）
	reDotNode = regexp.MustCompile(`^\s+("(?:[^"\\]|\\.)*") \[.*\];$`)
	reDotEdge = regexp.MustCompile(`^\s+("(?:[^"\\]|\\.)*") -> ("(?:[^"\\]|\\.)*")(?: \[.*\])?;$`)
	// Mermaid: n_id["..."]  と  n_a -->|"..."| n_b  と  style n_a ...
	reMermaidNode  = regexp.MustCompile(`^\s+(n_\w+)[\[\(\{]`)
	reMermaidEdge  = regexp.MustCompile(`^\s+(n_\w+) (?:-->|-\.->)(?:\|"[^"]*"\|)? (n_\w+)$`)
	reMermaidStyle = regexp.MustCompile(`^\s+style (n_\w+) `)
)

// FitGraph はグラフの記述 text（format は dot か mermaid）を max 文字（0 以下なら切らない）に
// 収める。途中の文字で切ると描けないので、辺と節点を単位に落とす: 根（太線の節点）に
// 近い辺から残し、残した辺の端の節点だけを書く。切ったら、何を落としたかをグラフの
// コメントの行で言う。
func FitGraph(text, format string, max int) string {
	n := utf8.RuneCountInString
	if max <= 0 || n(text) <= max {
		return text
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	const (
		other = iota
		nodeLine
		edgeLine
		styleLine
		frameLine // まとまり（subgraph）の枠の行
	)
	kind := make([]int, len(lines))
	ids := make([][2]string, len(lines))
	var roots []string
	nodeAt := map[string]int{}
	var edges []int
	// grp はまとまりの中の行のまとまりの番号（外なら -1）
	grp := make([]int, len(lines))
	frames := map[int][]int{}
	cur, groups := -1, 0
	for i, l := range lines {
		grp[i] = cur
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "subgraph "):
			cur = groups
			groups++
			grp[i] = cur
			kind[i] = frameLine
			frames[cur] = append(frames[cur], i)
			continue
		case cur >= 0 && (t == "end" || t == "}" || strings.HasPrefix(t, "label=")):
			kind[i] = frameLine
			frames[cur] = append(frames[cur], i)
			if !strings.HasPrefix(t, "label=") {
				cur = -1
			}
			continue
		}
		switch format {
		case "mermaid":
			if m := reMermaidEdge.FindStringSubmatch(l); m != nil {
				kind[i], ids[i] = edgeLine, [2]string{m[1], m[2]}
			} else if m := reMermaidStyle.FindStringSubmatch(l); m != nil {
				kind[i], ids[i] = styleLine, [2]string{m[1]}
				roots = append(roots, m[1])
			} else if m := reMermaidNode.FindStringSubmatch(l); m != nil && !strings.HasPrefix(strings.TrimSpace(l), "subgraph ") {
				kind[i], ids[i] = nodeLine, [2]string{m[1]}
			}
		default:
			if m := reDotEdge.FindStringSubmatch(l); m != nil {
				kind[i], ids[i] = edgeLine, [2]string{m[1], m[2]}
			} else if m := reDotNode.FindStringSubmatch(l); m != nil {
				kind[i], ids[i] = nodeLine, [2]string{m[1]}
				if strings.Contains(l, "penwidth=2") {
					roots = append(roots, m[1])
				}
			}
		}
		switch kind[i] {
		case nodeLine:
			nodeAt[ids[i][0]] = i
		case edgeLine:
			edges = append(edges, i)
		}
	}
	// 根からの近さ（向きは見ない）。根が無ければ書いた順
	dist := map[string]int{}
	queue := append([]string(nil), roots...)
	for _, r := range roots {
		dist[r] = 0
	}
	adj := map[string][]string{}
	for _, e := range edges {
		a, b := ids[e][0], ids[e][1]
		adj[a] = append(adj[a], b)
		adj[b] = append(adj[b], a)
	}
	for len(queue) > 0 {
		x := queue[0]
		queue = queue[1:]
		for _, y := range adj[x] {
			if _, ok := dist[y]; !ok {
				dist[y] = dist[x] + 1
				queue = append(queue, y)
			}
		}
	}
	far := func(id string) int {
		if d, ok := dist[id]; ok {
			return d
		}
		return 1 << 20
	}
	order := append([]int(nil), edges...)
	sort.SliceStable(order, func(i, j int) bool {
		// 辺の遠さは、遠い方の端で測る（遠い呼び出し元から近い節点への辺は後）
		edgeFar := func(e int) int {
			a, b := far(ids[e][0]), far(ids[e][1])
			if a > b {
				return a
			}
			return b
		}
		di, dj := edgeFar(order[i]), edgeFar(order[j])
		return di < dj
	})
	// 決まって書く行（頭、まとまりの枠、根の節点）の分を先に引く
	keep := make([]bool, len(lines))
	keptNode := map[string]bool{}
	used := 0
	for i, l := range lines {
		if kind[i] == other {
			keep[i] = true
			used += n(l) + 1
		}
	}
	// nodeCost は節点を足すときに増える文字数（まとまりの最初の節点なら枠の行も）
	nodeCost := func(id string) int {
		i, ok := nodeAt[id]
		if !ok || keptNode[id] {
			return 0
		}
		c := n(lines[i]) + 1
		if g := grp[i]; g >= 0 && !keep[frames[g][0]] {
			for _, f := range frames[g] {
				c += n(lines[f]) + 1
			}
		}
		return c
	}
	addNode := func(id string) int {
		c := nodeCost(id)
		i, ok := nodeAt[id]
		if !ok || keptNode[id] {
			return 0
		}
		keptNode[id] = true
		keep[i] = true
		if g := grp[i]; g >= 0 {
			for _, f := range frames[g] {
				keep[f] = true
			}
		}
		return c
	}
	for _, r := range roots {
		used += addNode(r)
	}
	budget := max - 200
	keptEdges := 0
	for _, e := range order {
		cost := n(lines[e]) + 1 + nodeCost(ids[e][0])
		if ids[e][1] != ids[e][0] {
			cost += nodeCost(ids[e][1])
		}
		if used+cost > budget {
			break
		}
		keep[e] = true
		keptEdges++
		used += n(lines[e]) + 1 + addNode(ids[e][0]) + addNode(ids[e][1])
	}
	// 辺の無い節点（まとまりの中だけにある節点など）は、余れば足す
	for i := range lines {
		if kind[i] == nodeLine && !keep[i] && len(adj[ids[i][0]]) == 0 && used+nodeCost(ids[i][0]) <= budget {
			used += addNode(ids[i][0])
		}
	}
	var out strings.Builder
	for i, l := range lines {
		if kind[i] == styleLine && !keptNode[ids[i][0]] {
			continue
		}
		if keep[i] || kind[i] == styleLine {
			out.WriteString(l + "\n")
		}
	}
	nodes := len(nodeAt)
	which := "nearest to the root first"
	if len(roots) == 0 {
		which = "in the order drawn"
	}
	note := fmt.Sprintf("cut at %d characters: kept %d of %d edges and %d of %d nodes, %s; narrow the question for the rest", max, keptEdges, len(edges), len(keptNode), nodes, which)
	return out.String() + GraphComment(format, note)
}
