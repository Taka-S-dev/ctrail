package render

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// 答えをグラフの記述（Graphviz の DOT、Mermaid の flowchart）にする。結果の構造体
// だけから描き、文章の答えと JSON は変えない。節点は名前で、同じ名前の別の定義
// （別のファイルの static）があるときだけ name@file で分ける。辺には、関数ポインタを
// 通す段（via .member）、マクロを通す段、#if と実行の条件を短くして添える。

// GraphFormats は --format に渡せるグラフの形式。
var GraphFormats = []string{"dot", "mermaid"}

// IsGraphFormat は f がグラフの形式か。
func IsGraphFormat(f string) bool {
	for _, g := range GraphFormats {
		if f == g {
			return true
		}
	}
	return false
}

// 節点の種類。描き方（形）だけを変える。
const (
	kindFunc     = ""
	kindRoot     = "root"
	kindTable    = "table"
	kindIndirect = "indirect"
	kindMacro    = "macro"
	kindState    = "state"
	kindFile     = "file"
)

type gnode struct {
	name, file, kind string
}

type gedge struct {
	from, to string // 節点のキー
	label    string
	dashed   bool
}

// graph は描く前の節点と辺。キーは name + "\x00" + file。
type graph struct {
	title string
	nodes []gnode
	index map[string]int
	edges []gedge
	// groups は節点のまとまり（cycles の 1 つの循環ごと）。キーの並び
	groups []ggroup
}

type ggroup struct {
	label string
	keys  []string
}

func newGraph(title string) *graph {
	return &graph{title: title, index: map[string]int{}}
}

func gkey(name, file string) string { return name + "\x00" + file }

// node は節点を足してキーを返す。同じキーなら最初のものを使う（根の印だけは後からでも付ける）。
func (g *graph) node(name, file, kind string) string {
	k := gkey(name, file)
	if i, ok := g.index[k]; ok {
		if kind == kindRoot {
			g.nodes[i].kind = kindRoot
		}
		return k
	}
	g.index[k] = len(g.nodes)
	g.nodes = append(g.nodes, gnode{name: name, file: file, kind: kind})
	return k
}

func (g *graph) edge(from, to, label string, dashed bool) {
	g.edges = append(g.edges, gedge{from: from, to: to, label: label, dashed: dashed})
}

// gnodeOut は描く節点（id は形式ごとに作り直す前の、安定した名前）。
type gnodeOut struct {
	id, name, file, kind string
}

// resolve は節点を描く形にまとめる。ファイルの分からない節点（根、経路の終わり）は、
// 同じ名前でファイルの分かる節点が 1 つだけならそれと同じものとみなす。名前が
// 1 つの節点にしか無ければ id は名前、複数なら name@file。
func (g *graph) resolve() ([]gnodeOut, map[string]int, []gedge) {
	files := map[string][]string{}
	for _, n := range g.nodes {
		if n.file != "" {
			files[n.name] = append(files[n.name], n.file)
		}
	}
	alias := map[string]string{}
	for _, n := range g.nodes {
		k := gkey(n.name, n.file)
		alias[k] = k
		if n.file == "" && len(files[n.name]) == 1 {
			alias[k] = gkey(n.name, files[n.name][0])
		}
	}
	count := map[string]int{}
	for _, n := range g.nodes {
		if alias[gkey(n.name, n.file)] == gkey(n.name, n.file) {
			count[n.name]++
		}
	}
	var out []gnodeOut
	at := map[string]int{} // キー → out の添字（別名も引ける）
	for _, n := range g.nodes {
		k := gkey(n.name, n.file)
		if alias[k] != k {
			continue
		}
		id := n.name
		if count[n.name] > 1 && n.file != "" {
			id = n.name + "@" + n.file
		}
		at[k] = len(out)
		out = append(out, gnodeOut{id: id, name: n.name, file: n.file, kind: n.kind})
	}
	for k, to := range alias {
		if k == to {
			continue
		}
		at[k] = at[to]
		// 根の印は、まとめた先に移す
		if g.nodes[g.index[k]].kind == kindRoot {
			out[at[to]].kind = kindRoot
		}
	}
	var edges []gedge
	seen := map[string]bool{}
	for _, ed := range g.edges {
		ed.from, ed.to = strconv.Itoa(at[ed.from]), strconv.Itoa(at[ed.to])
		sig := ed.from + ">" + ed.to + ">" + ed.label
		if seen[sig] {
			continue
		}
		seen[sig] = true
		edges = append(edges, ed)
	}
	return out, at, edges
}

// Graph は g を format（dot / mermaid）で描く。
func (g *graph) render(format string) string {
	nodes, at, edges := g.resolve()
	if format == "mermaid" {
		return g.mermaid(nodes, at, edges)
	}
	return g.dot(nodes, at, edges)
}

// DotQuote は DOT の "..." の中に置ける形にする（\ と " を逃がし、改行は \n にする）。
func DotQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

// dotLabel は行ごとに逃がしてから \n でつなぐ（\n は DOT の改行）。
func dotLabel(lines ...string) string {
	var parts []string
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", " ")
	for _, l := range lines {
		if l != "" {
			parts = append(parts, r.Replace(l))
		}
	}
	return `"` + strings.Join(parts, `\n`) + `"`
}

func (g *graph) dot(nodes []gnodeOut, at map[string]int, edges []gedge) string {
	var b strings.Builder
	fmt.Fprintf(&b, "digraph %s {\n", DotQuote(g.title))
	b.WriteString("  rankdir=LR;\n  node [shape=box, fontname=\"Helvetica\"];\n  edge [fontname=\"Helvetica\", fontsize=10];\n")
	inGroup := map[int]bool{}
	for gi, gr := range g.groups {
		fmt.Fprintf(&b, "  subgraph %s {\n    label=%s;\n", DotQuote("cluster_"+strconv.Itoa(gi+1)), DotQuote(gr.label))
		for _, k := range gr.keys {
			i := at[k]
			if inGroup[i] {
				continue
			}
			inGroup[i] = true
			b.WriteString("    " + dotNode(nodes[i]) + "\n")
		}
		b.WriteString("  }\n")
	}
	for i, n := range nodes {
		if !inGroup[i] {
			b.WriteString("  " + dotNode(n) + "\n")
		}
	}
	for _, ed := range edges {
		f, _ := strconv.Atoi(ed.from)
		t, _ := strconv.Atoi(ed.to)
		var attrs []string
		if ed.label != "" {
			attrs = append(attrs, "label="+DotQuote(ed.label))
		}
		if ed.dashed {
			attrs = append(attrs, "style=dashed")
		}
		a := ""
		if len(attrs) > 0 {
			a = " [" + strings.Join(attrs, ", ") + "]"
		}
		fmt.Fprintf(&b, "  %s -> %s%s;\n", DotQuote(nodes[f].id), DotQuote(nodes[t].id), a)
	}
	b.WriteString("}\n")
	return b.String()
}

func dotNode(n gnodeOut) string {
	attrs := []string{"label=" + dotLabel(n.name, n.file)}
	switch n.kind {
	case kindRoot:
		attrs = append(attrs, "style=bold", "penwidth=2")
	case kindTable:
		attrs = append(attrs, "shape=note")
	case kindIndirect:
		attrs = append(attrs, "shape=ellipse", "style=dashed")
	case kindMacro:
		attrs = append(attrs, "shape=hexagon")
	case kindState:
		attrs = append(attrs, "shape=ellipse")
	case kindFile:
		attrs = append(attrs, "shape=folder")
	}
	return DotQuote(n.id) + " [" + strings.Join(attrs, ", ") + "];"
}

// MermaidText は Mermaid の "..." の中に置ける形にする。" と記号は実体参照（#quot; など）に
// し、改行は空白にする。# も逃がす（#if の # が実体参照の始まりと読まれないように）。
func MermaidText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString("#quot;")
		case '#':
			b.WriteString("#35;")
		case '<':
			b.WriteString("#lt;")
		case '>':
			b.WriteString("#gt;")
		case '&':
			b.WriteString("#amp;")
		case '|':
			b.WriteString("#124;")
		case '`':
			b.WriteString("#96;")
		case '\r':
		case '\n', '\t':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// MermaidID は Mermaid の節点の名前に使える形（英数字と _ だけ、n_ で始める）にする。
// n_ を付けるのは、数字で始まる名前と、予約語（end など）を避けるため。
func MermaidID(s string) string {
	var b strings.Builder
	b.WriteString("n_")
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func (g *graph) mermaid(nodes []gnodeOut, at map[string]int, edges []gedge) string {
	// 記号を _ にすると別の名前が同じ id になることがある（a.b と a_b）。後から来た方に番号を付ける
	ids := make([]string, len(nodes))
	used := map[string]bool{}
	for i, n := range nodes {
		id := MermaidID(n.id)
		for k := 2; used[id]; k++ {
			id = MermaidID(n.id) + "_" + strconv.Itoa(k)
		}
		used[id] = true
		ids[i] = id
	}
	var b strings.Builder
	// 題は YAML の前置きなので、YAML の "..." として逃がす（実体参照はそこでは読まれない）
	title := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ", "\r", "").Replace(g.title)
	b.WriteString("---\ntitle: \"" + title + "\"\n---\n")
	b.WriteString("flowchart LR\n")
	inGroup := map[int]bool{}
	for gi, gr := range g.groups {
		fmt.Fprintf(&b, "  subgraph g%d[\"%s\"]\n", gi+1, MermaidText(gr.label))
		for _, k := range gr.keys {
			i := at[k]
			if inGroup[i] {
				continue
			}
			inGroup[i] = true
			b.WriteString("    " + mermaidNode(ids[i], nodes[i]) + "\n")
		}
		b.WriteString("  end\n")
	}
	for i, n := range nodes {
		if !inGroup[i] {
			b.WriteString("  " + mermaidNode(ids[i], n) + "\n")
		}
	}
	for _, ed := range edges {
		f, _ := strconv.Atoi(ed.from)
		t, _ := strconv.Atoi(ed.to)
		arrow := "-->"
		if ed.dashed {
			arrow = "-.->"
		}
		label := ""
		if ed.label != "" {
			label = "|\"" + MermaidText(ed.label) + "\"|"
		}
		fmt.Fprintf(&b, "  %s %s%s %s\n", ids[f], arrow, label, ids[t])
	}
	for i, n := range nodes {
		if n.kind == kindRoot {
			fmt.Fprintf(&b, "  style %s stroke-width:3px\n", ids[i])
		}
	}
	return b.String()
}

func mermaidNode(id string, n gnodeOut) string {
	text := MermaidText(n.name)
	if n.file != "" {
		text += "<br/>" + MermaidText(n.file)
	}
	open, close := "[\"", "\"]"
	switch n.kind {
	case kindTable:
		open, close = "[/\"", "\"/]"
	case kindIndirect:
		open, close = "([\"", "\"])"
	case kindMacro:
		open, close = "{{\"", "\"}}"
	case kindState:
		open, close = "(\"", "\")"
	case kindFile:
		open, close = "[[\"", "\"]]"
	}
	return id + open + text + close
}

// condNote は辺に添える条件（#if と実行の条件）を短くしたもの。
func condNote(c *engine.Cond, when []string) string {
	var parts []string
	if len(when) > 0 {
		parts = append(parts, "when "+clip(strings.Join(when, "; "), 40))
	}
	if c != nil && len(c.If) > 0 {
		parts = append(parts, "#if "+clip(strings.Join(c.If, " && "), 40))
	}
	if c != nil && c.Built == "no" {
		parts = append(parts, "compiled out by the profile")
	}
	return strings.Join(parts, "; ")
}

func joinNote(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "; ")
}

func splitWord(w string) (string, string) {
	if i := strings.Index(w, "@"); i > 0 {
		return w[:i], w[i+1:]
	}
	return w, ""
}

// CallersGraph は呼び出し元の木を、呼ぶ側から呼ばれる側への辺で描く。
func CallersGraph(r engine.CallersResult, format string) string {
	g := newGraph("callers of " + r.Word)
	name, file := splitWord(r.Word)
	root := g.node(name, file, kindRoot)
	var walk func(ns []engine.CallerNode, callee string)
	walk = func(ns []engine.CallerNode, callee string) {
		for _, n := range ns {
			label, kind, dashed := "", kindFunc, false
			fn := n.Func
			switch {
			case n.Define != "":
				fn, kind = "(#define "+n.Define+")", kindTable
				label, dashed = "macro body", true
			case n.Func == "":
				fn, kind = "(registration)", kindTable
				label, dashed = "registered", true
			case n.Teardown != "":
				label, dashed = "removes it", true
			case n.Table:
				kind, dashed = kindTable, true
				label = "table"
				if n.Slot != nil {
					label = "table ." + n.Slot.Member
				}
			case n.Through != "":
				label, dashed = "via "+n.Through, true
			case n.Param > 0:
				label, dashed = "via param #"+strconv.Itoa(n.Param), true
			case n.ViaMacro != "":
				label = "macro " + n.ViaMacro
			case n.Indirect:
				label, dashed = "pointer", true
			}
			k := g.node(fn, n.File, kind)
			g.edge(k, callee, joinNote(label, condNote(n.Cond, n.When)), dashed)
			walk(n.Callers, k)
		}
	}
	walk(r.Callers, root)
	return g.render(format)
}

// CalleesGraph は呼び出し先の木を描く。関数ポインタを通す呼び出しは破線の節点にする。
func CalleesGraph(r engine.CalleesResult, format string) string {
	caller := r.Caller
	if caller == "" {
		caller = r.File + ":" + strconv.Itoa(r.Line)
	}
	g := newGraph("callees of " + caller)
	root := g.node(caller, r.File, kindRoot)
	indirect := func(from string, calls []engine.IndirectCall) {
		for _, ic := range calls {
			name, via := "->"+ic.Name, "via ."+ic.Name
			switch {
			case ic.Pointer:
				// 関数の外の関数ポインタの変数（フック）
				name, via = ic.Name, "via "+ic.Name
			case ic.Receiver != "":
				name = ic.Receiver + "->" + ic.Name
			}
			k := g.node(name, "", kindIndirect)
			g.edge(from, k, via, true)
			// 引いた行き先（最初の数件）。残りの数は節点の先に書く
			for _, t := range ic.Targets {
				g.edge(k, g.node(t, "", kindFunc), "", true)
			}
			if rest := ic.Total - len(ic.Targets); rest > 0 {
				g.edge(k, g.node("+"+strconv.Itoa(rest)+" more", "", kindIndirect), "", true)
			}
		}
	}
	var walk func(cs []engine.Callee, from string)
	walk = func(cs []engine.Callee, from string) {
		for _, c := range cs {
			file := ""
			if c.Def != nil {
				file = c.Def.File
			}
			kind := kindFunc
			if c.Macro {
				kind = kindMacro
			}
			label, dashed := "", false
			switch {
			case c.Via != "":
				label, dashed = "via "+c.Via, true
			case c.Param > 0:
				label, dashed, kind = "param #"+strconv.Itoa(c.Param), true, kindIndirect
			case c.Kind == "local":
				dashed, kind = true, kindIndirect
			case c.ViaMacro != "":
				label = "macro " + c.ViaMacro
			}
			k := g.node(c.Name, file, kind)
			g.edge(from, k, joinNote(label, condNote(c.Cond, c.When)), dashed)
			walk(c.Children, k)
			indirect(k, c.Indirect)
		}
	}
	walk(r.Callees, root)
	indirect(root, r.Indirect)
	return g.render(format)
}

// PathGraph は経路を1本の鎖で描く。path F F（再帰）なら F に戻る輪になる。
func PathGraph(r engine.PathResult, format string) string {
	g := newGraph("path " + r.From + " -> " + r.To)
	if !r.Found || len(r.Path) == 0 {
		g.node(r.From, "", kindRoot)
		g.node(r.To, "", kindRoot)
		return g.render(format)
	}
	keys := make([]string, len(r.Path))
	for i, s := range r.Path {
		kind := kindFunc
		if i == 0 {
			kind = kindRoot
		}
		keys[i] = g.node(s.Func, s.File, kind)
	}
	for i := 0; i+1 < len(r.Path); i++ {
		s := r.Path[i]
		label, dashed := "", false
		if s.Via != "" {
			label, dashed = "via "+s.Via, true
		}
		g.edge(keys[i], keys[i+1], joinNote(label, condNote(s.Cond, nil)), dashed)
	}
	return g.render(format)
}

// PathsGraph は path --all の経路を 1 つの図に重ねる（同じ関数は 1 つの節点、同じ段は 1 本の辺）。
func PathsGraph(r engine.PathsResult, format string) string {
	g := newGraph("paths " + r.From + " -> " + r.To)
	if !r.Found {
		g.node(r.From, "", kindRoot)
		g.node(r.To, "", kindRoot)
		return g.render(format)
	}
	seen := map[string]bool{}
	for _, p := range r.Paths {
		keys := make([]string, len(p.Path))
		for i, s := range p.Path {
			kind := kindFunc
			if i == 0 {
				kind = kindRoot
			}
			keys[i] = g.node(s.Func, s.File, kind)
		}
		for i := 0; i+1 < len(p.Path); i++ {
			if seen[keys[i]+" -> "+keys[i+1]] {
				continue
			}
			seen[keys[i]+" -> "+keys[i+1]] = true
			s := p.Path[i]
			label, dashed := "", false
			if s.Via != "" {
				label, dashed = "via "+s.Via, true
			}
			g.edge(keys[i], keys[i+1], joinNote(label, condNote(s.Cond, nil)), dashed)
		}
	}
	return g.render(format)
}

// ImpactGraph は影響の届く関数を、使う側から使われる側への辺で描く。
func ImpactGraph(r engine.ImpactResult, format string) string {
	g := newGraph("impact of " + r.Word)
	name, file := splitWord(r.Word)
	root := g.node(name, file, kindRoot)
	byName := map[string]string{name: root}
	for _, lv := range r.Levels {
		added := map[string]string{}
		for _, f := range lv.Funcs {
			fn, kind := f.Func, kindFunc
			if fn == "" {
				fn = "(file scope)"
			}
			label, dashed := "", false
			switch {
			case f.Table:
				kind, dashed, label = kindTable, true, "table"
				if f.Slot != nil {
					label = "table ." + f.Slot.Member
				}
			case f.PointerOnly:
				label, dashed = "pointer", true
			}
			k := g.node(fn, f.File, kind)
			// Via は前の段の関数の名前。同じ名前が前の段に複数あれば、最初に見たもの
			to, ok := byName[f.Via]
			if !ok {
				to = g.node(f.Via, "", kindFunc)
			}
			g.edge(k, to, joinNote(label, condNote(f.Cond, nil)), dashed)
			if _, seen := byName[f.Func]; !seen && f.Func != "" {
				added[f.Func] = k
			}
		}
		for n, k := range added {
			byName[n] = k
		}
	}
	return g.render(format)
}

// StatesGraph は状態の遷移を、状態から状態への辺（関数の名前付き）で描く。
func StatesGraph(r engine.StatesResult, format string) string {
	s := r.Summary
	g := newGraph("states of " + s.Var)
	for _, st := range s.States {
		g.node(st, "", kindState)
	}
	for _, fr := range s.From {
		from := fr.From
		if from == "" {
			from = "(unknown)"
		}
		fk := g.node(from, "", kindState)
		for _, ed := range fr.Edges {
			fn := ""
			if ed.Fn >= 0 && ed.Fn < len(s.Funcs) {
				fn = s.Funcs[ed.Fn]
				if i := strings.LastIndex(fn, ":"); i >= 0 {
					fn = fn[i+1:]
				}
			}
			if ed.Via != "" {
				fn = joinNote(fn, "via "+ed.Via)
			}
			g.edge(fk, g.node(ed.To, "", kindState), fn, ed.Fell)
		}
	}
	return g.render(format)
}

// IncludesGraph は #include の組を、取り込む側から取り込まれる側への辺で描く。
func IncludesGraph(r engine.IncludesResult, format string) string {
	title := "includes of " + r.File
	if r.Reverse {
		title = "includers of " + r.File
	}
	g := newGraph(title)
	g.node(r.File, "", kindRoot)
	links := append([]engine.IncludeLink(nil), r.Links...)
	sort.SliceStable(links, func(i, j int) bool {
		if links[i].From != links[j].From {
			return links[i].From < links[j].From
		}
		return links[i].To < links[j].To
	})
	for _, l := range links {
		g.edge(g.node(l.From, "", kindFile), g.node(l.To, "", kindFile), "", false)
	}
	return g.render(format)
}

// CyclesGraph は循環ごとにまとめて、その中の呼び出し（#include）を描く。
func CyclesGraph(r engine.CyclesResult, format string) string {
	title := "cycles under " + r.Scope
	if r.Includes {
		title = "include cycles under " + r.Scope
	}
	g := newGraph(title)
	kind := kindFunc
	if r.Includes {
		kind = kindFile
	}
	for i, c := range r.Cycles {
		gr := ggroup{label: "cycle " + strconv.Itoa(i+1) + " (" + strconv.Itoa(c.Size) + ")"}
		for _, n := range c.Nodes {
			gr.keys = append(gr.keys, g.node(n.Name, "", kind))
		}
		g.groups = append(g.groups, gr)
		for _, ed := range c.Edges {
			g.edge(g.node(ed.From, "", kind), g.node(ed.To, "", kind), "", false)
		}
	}
	return g.render(format)
}
