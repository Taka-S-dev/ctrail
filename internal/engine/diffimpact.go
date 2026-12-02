package engine

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 差分（unified diff）から影響を出す。「このパッチで何が壊れうるか」を 1 回で答える。
// git diff でも svn diff でも同じ形なので、版の管理の道具には頼らず、差分の文字を受け取る。
//
//  1. 変わった行（足した行の位置と、消した行の位置）を、今のファイルの関数の範囲に当てる
//  2. 関数の外の変更は、その行に書かれた名前を起点にする（#define、宣言、struct のメンバー）
//  3. 起点ごとに impact を回し、届いた関数を（関数, ファイル）でまとめる
//  4. ヘッダーが変わっていれば、それを取り込むソースの数を出す
//
// 消したファイル（+++ /dev/null）は今のツリーに無いので、差分の消した行だけから、そこに
// あった関数・マクロ・型の名前を起点にし、残ったツリーで名前を探す。消した本体そのものは
// ツリーに無く読めないことを答えに書く。

// Seed は差分から決めた起点1つ。
type Seed struct {
	Name  string `json:"name"`
	File  string `json:"file"`
	Line  int    `json:"line,omitempty"` // 関数なら定義の行、それ以外は変わった行
	Kind  string `json:"kind"`           // func / define / decl / removed
	Lines string `json:"lines,omitempty"`
}

// DiffFunc は差分から届く関数1つ。impact NAME の段の行と同じ形で、どこから来たかを読める
// ように、すぐ下の段の名前（From）と、届いた変更（Changes）を持つ。
type DiffFunc struct {
	Func  string `json:"func"`
	File  string `json:"file"`
	Line  int    `json:"line,omitempty"`
	Depth int    `json:"depth"` // 起点からの段（一番近い起点からの）
	// From はこの関数が呼んでいる（使っている）、すぐ下の段の名前。一番近い段から
	// 届いたものを、最大 5 つ
	From []string `json:"from"`
	// How は From との関係が呼び出しでないときの言い方（impact の段の行と同じ）
	How      string `json:"how,omitempty"`
	CallLine int    `json:"call_line,omitempty"`
	// Changes は届いた変更（起点）の名前
	Changes []string `json:"changes"`
	// Table は関数ではなく関数ポインタの表
	Table       bool  `json:"table,omitempty"`
	Entry       bool  `json:"entry,omitempty"`
	PointerOnly bool  `json:"pointer_only,omitempty"`
	Cond        *Cond `json:"cond,omitempty"`
}

// HeaderReach はヘッダーの変更が届くソース。
type HeaderReach struct {
	Header  string `json:"header"`
	Sources int    `json:"sources"`
	Files   int    `json:"files"`
	Capped  bool   `json:"capped,omitempty"`
}

type DiffImpactResult struct {
	Files   []string      `json:"files"` // 差分に出てきたファイル（ツリーにあるもの）
	Missing []string      `json:"missing,omitempty"`
	Seeds   []Seed        `json:"seeds"`
	Funcs   []DiffFunc    `json:"funcs"`
	Headers []HeaderReach `json:"headers,omitempty"`
	ByDir   []DirCount    `json:"by_dir,omitempty"`
	// Deleted は差分が消したファイル。起点は消した行から拾った名前で、本体はもうツリーに無い
	Deleted []string `json:"deleted,omitempty"`
	// Renamed は名前を変えたファイル（"旧 -> 新"）。旧い名前で #include していた所が壊れる
	Renamed []string `json:"renamed,omitempty"`
	// TableNotes は起点の関数が入っている表について辿らなかったもの（impact と同じ。表ごとに 1 つ）
	TableNotes []TableNote `json:"table_notes,omitempty"`
	Truncated  bool        `json:"truncated,omitempty"`
	Hint       string      `json:"hint,omitempty"`
}

// fileChange は差分の1ファイル分: 今のファイルの、変わった行と消した行の位置。
type fileChange struct {
	path    string
	oldPath string // 変更前のパス（新しく足したファイルは空）
	deleted bool   // ファイルを消した（path は消したファイルのパス）
	// renamed は git の rename from/to で名前を変えたこと（diff -u の --- と +++ のパスが
	// 違うだけなら、比べた2つのツリーの名前の違いなので名前の変更とは見ない）
	renamed bool
	added   []int    // 足した（書き換えた）行の、新しい側の行番号
	removed []int    // 消した行があった位置（新しい側の行番号）
	oldText []string // 消した行の中身（消した定義の名前を拾う）
	newText map[int]string
	// cuts は続けて消した行の塊（at は新しい側で、塊の次に残った行）
	cuts []removedRun
}

type removedRun struct {
	at    int
	lines []string
}

var (
	reHunk     = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)
	reDiffFile = regexp.MustCompile(`^\+\+\+ (.+?)(?:\t.*|\s+\((?:working copy|revision \d+|nonexistent)\))?$`)
	reDiffOld  = regexp.MustCompile(`^--- (.+?)(?:\t.*|\s+\((?:working copy|revision \d+|nonexistent)\))?$`)
)

// diffPath は ---/+++ の行のパスを読む。git が引用符で囲んだパス（空白や非 ASCII を含む
// "b/dir/a b.c"）は外し、a/ b/ と ./ を落とす。/dev/null はそのまま返す。
func diffPath(raw, side string) string {
	p := strings.TrimSpace(raw)
	if strings.HasPrefix(p, `"`) {
		if u, err := strconv.Unquote(p); err == nil {
			p = u
		}
	}
	if p == "/dev/null" {
		return p
	}
	p = strings.TrimPrefix(strings.TrimPrefix(p, side), "./")
	return filepath.ToSlash(p)
}

// parseUnifiedDiff は unified diff を読む。パスの a/ b/ と、svn の (working copy) を外す。
// 塊の中の行は、見出しの行数（`@@ -a,b +c,d @@`）の分だけ読む。塊の外の行（svn の
// `Property changes on:` と `## -0,0 +1 ##`、git の `index` や `new file mode`）を中身と
// 読まないため。中身が `-- ` や `++ ` で始まる行も、塊の中なら見出しと取り違えない。
func parseUnifiedDiff(text string) []*fileChange {
	var out []*fileChange
	var cur *fileChange
	// oldPath は直前の --- の行のパス、renamed は git の rename from/to で作った変更
	// （中身の差分が続けば、その +++ の行で同じものを使う）
	oldPath, renameFrom := "", ""
	var renamed *fileChange
	newLine, oldLeft, newLeft := 0, 0, 0
	var run *removedRun
	endRun := func() {
		if run != nil && cur != nil {
			cur.cuts = append(cur.cuts, *run)
		}
		run = nil
	}
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		if oldLeft > 0 || newLeft > 0 {
			switch {
			case strings.HasPrefix(l, `\`): // \ No newline at end of file
				continue
			case strings.HasPrefix(l, "+"):
				endRun()
				if cur != nil {
					cur.added = append(cur.added, newLine)
					cur.newText[newLine] = l[1:]
				}
				newLine++
				newLeft--
			case strings.HasPrefix(l, "-"):
				if cur != nil {
					cur.removed = append(cur.removed, newLine)
					cur.oldText = append(cur.oldText, l[1:])
					if run == nil {
						run = &removedRun{at: newLine}
					}
					run.lines = append(run.lines, l[1:])
				}
				oldLeft--
			default: // 前後の行（空行は先頭の空白が落ちていることがある）
				endRun()
				newLine++
				oldLeft--
				newLeft--
			}
			if oldLeft <= 0 && newLeft <= 0 {
				endRun()
			}
			continue
		}
		switch {
		case strings.HasPrefix(l, "--- "):
			oldPath = ""
			if m := reDiffOld.FindStringSubmatch(l); m != nil {
				oldPath = diffPath(m[1], "a/")
			}
		case strings.HasPrefix(l, "+++ "):
			m := reDiffFile.FindStringSubmatch(l)
			if m == nil {
				cur = nil
				continue
			}
			p := diffPath(m[1], "b/")
			if strings.HasSuffix(l, "(nonexistent)") && oldPath != "" && oldPath != "/dev/null" {
				p = "/dev/null" // svn の消したファイル
			}
			if oldPath == "/dev/null" {
				oldPath = ""
			}
			switch {
			case p == "/dev/null" && oldPath == "":
				cur = nil
				continue
			case p == "/dev/null":
				// 消したファイル。消した行（-）を読むために、旧いパスで残す
				cur = &fileChange{path: oldPath, oldPath: oldPath, deleted: true, newText: map[int]string{}}
				out = append(out, cur)
			case renamed != nil && renamed.path == p:
				cur = renamed
			default:
				cur = &fileChange{path: p, oldPath: oldPath, newText: map[int]string{}}
				out = append(out, cur)
			}
			oldPath = ""
		case strings.HasPrefix(l, "rename from "):
			renameFrom = diffPath(strings.TrimPrefix(l, "rename from "), "")
		case strings.HasPrefix(l, "rename to ") && renameFrom != "":
			renamed = &fileChange{path: diffPath(strings.TrimPrefix(l, "rename to "), ""), oldPath: renameFrom, renamed: true, newText: map[int]string{}}
			out = append(out, renamed)
			renameFrom = ""
		case strings.HasPrefix(l, "@@"):
			if m := reHunk.FindStringSubmatch(l); m != nil {
				newLine, _ = strconv.Atoi(m[2])
				oldLeft, newLeft = 1, 1
				if m[1] != "" {
					oldLeft, _ = strconv.Atoi(m[1])
				}
				if m[3] != "" {
					newLeft, _ = strconv.Atoi(m[3])
				}
			}
		case strings.HasPrefix(l, "Index: "), strings.HasPrefix(l, "diff "), strings.HasPrefix(l, "Property changes on:"):
			cur = nil // 次のファイル（または属性だけの差分）。+++ の行で決め直す
			renamed, renameFrom, oldPath = nil, "", ""
		}
	}
	return out
}

var (
	reDiffDefine = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_]\w*)`)
	reDiffDecl   = regexp.MustCompile(`([A-Za-z_]\w*)\s*(?:\[[^\]]*\]\s*)*(?:=[^;]*)?;\s*(?:/[/*].*)?$`)
	// 関数の宣言（プロトタイプ）。引数を変えると呼び出す側が全部変わる
	reDiffProto = regexp.MustCompile(`^(?:[A-Za-z_][\w\s*]*?[\s*])?([A-Za-z_]\w*)\s*\([^;{]*\)\s*;`)
)

const diffSeedMax = 40

// DiffImpactOptions は impact --diff の指定。
type DiffImpactOptions struct {
	Diff  string // unified diff の文字
	Depth int    // 起点からの段（impact NAME と同じ。既定 3）
	Dir   string
}

// DiffImpact は差分から届く関数を、起点ごとの impact をまとめて返す。
func (e *Engine) DiffImpact(ctx context.Context, o DiffImpactOptions) (DiffImpactResult, error) {
	res := DiffImpactResult{Files: []string{}, Seeds: []Seed{}, Funcs: []DiffFunc{}}
	changes := parseUnifiedDiff(o.Diff)
	if len(changes) == 0 {
		return res, errors.New("no file changes found in the diff (expected unified diff: `git diff`, `svn diff`, `diff -u`)")
	}
	// 段の数え方は impact NAME と同じ（起点ごとに Impact を回す。既定も同じ）
	depth := o.Depth
	seen := map[string]bool{}
	addSeed := func(s Seed) {
		k := s.Name + "@" + s.File
		if seen[k] || len(res.Seeds) >= diffSeedMax {
			if len(res.Seeds) >= diffSeedMax {
				res.Truncated = true
			}
			return
		}
		seen[k] = true
		res.Seeds = append(res.Seeds, s)
	}
	var headers []string
	for _, c := range changes {
		if c.deleted {
			res.Deleted = append(res.Deleted, c.path)
			for _, s := range deletedSeeds(c) {
				addSeed(s)
			}
			continue
		}
		if c.renamed {
			res.Renamed = append(res.Renamed, c.oldPath+" -> "+c.path)
		}
		rel, abs, ok := e.locateDiffPath(c.path)
		if !ok {
			res.Missing = append(res.Missing, c.path)
			continue
		}
		res.Files = append(res.Files, rel)
		if isHeader(rel) {
			headers = append(headers, rel)
		}
		lines, err := search.CachedLines(abs)
		if err != nil {
			continue
		}
		frs := search.FunctionRanges(lines)
		inFunc := func(n int) (search.FuncRange, bool) {
			var best search.FuncRange
			found := false
			for _, fr := range frs {
				if fr.Start <= n && n <= fr.End {
					best, found = fr, true
				}
			}
			return best, found
		}
		touched := map[string][]int{}
		var order []string
		touch := func(n int) {
			if fr, ok := inFunc(n); ok {
				if _, seen := touched[fr.Name]; !seen {
					order = append(order, fr.Name)
				}
				touched[fr.Name] = append(touched[fr.Name], n)
				return
			}
			// 関数の外: その行に書かれた名前
			t := c.newText[n]
			if t == "" && n >= 1 && n <= len(lines) {
				t = lines[n-1]
			}
			if m := reDiffDefine.FindStringSubmatch(t); m != nil {
				addSeed(Seed{Name: m[1], File: rel, Line: n, Kind: "define"})
			} else if m := reDiffProto.FindStringSubmatch(strings.TrimSpace(t)); m != nil && !cKeyword[m[1]] {
				addSeed(Seed{Name: m[1], File: rel, Line: n, Kind: "decl"})
			} else if m := reDiffDecl.FindStringSubmatch(strings.TrimSpace(t)); m != nil && !strings.HasPrefix(strings.TrimSpace(t), "#") {
				addSeed(Seed{Name: m[1], File: rel, Line: n, Kind: "decl"})
			}
		}
		for _, n := range c.added {
			touch(n)
		}
		for _, cut := range c.cuts {
			// 関数を丸ごと消したなら、起点はその関数（呼んでいた所が壊れる）。消した塊の
			// 次に残った行は、後ろの関数の中だが、その関数は変わっていない
			gone := search.FunctionRanges(cut.lines)
			whole := false
			for _, fr := range gone {
				if !fr.Table && fr.End <= len(cut.lines) && strings.Contains(strings.Join(cut.lines[fr.Start-1:fr.End], "\n"), "}") {
					addSeed(Seed{Name: fr.Name, File: rel, Kind: "removed"})
					whole = true
				}
			}
			if whole {
				continue
			}
			// 消した行は、その位置を囲む関数の変更。関数の最初の行の前で消したもの（上の
			// コメントや前の関数の終わり）は、その関数の中ではない
			if fr, ok := inFunc(cut.at); ok && cut.at > fr.Start {
				touch(cut.at)
			}
		}
		for _, t := range c.oldText {
			if m := reDiffDefine.FindStringSubmatch(t); m != nil {
				addSeed(Seed{Name: m[1], File: rel, Kind: "removed"})
			}
		}
		for _, name := range order {
			ls := touched[name]
			sort.Ints(ls)
			fr, _ := inFunc(ls[0])
			span := strconv.Itoa(ls[0])
			if ls[len(ls)-1] != ls[0] {
				span += "-" + strconv.Itoa(ls[len(ls)-1])
			}
			addSeed(Seed{Name: name, File: rel, Line: fr.Start, Kind: "func", Lines: span})
		}
	}

	// 起点ごとに impact（並列）
	results := make([]ImpactResult, len(res.Seeds))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, s := range res.Seeds {
		wg.Add(1)
		go func(i int, s Seed) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			word := s.Name
			if s.Kind == "func" {
				word = s.Name + "@" + s.File
			}
			r, err := e.Impact(ctx, ImpactOptions{Word: word, Depth: depth, Dir: o.Dir})
			if err == nil {
				results[i] = r
			}
		}(i, s)
	}
	wg.Wait()
	// 起点ごとの段を（関数, ファイル）でまとめる。一番近い段の行を残し、同じ段から
	// 届いたものは、すぐ下の名前を足す
	merged := map[string]*DiffFunc{}
	seenNote := map[string]bool{}
	for i, r := range results {
		res.Truncated = res.Truncated || r.Truncated
		for _, n := range r.TableNotes {
			if !seenNote[n.Table+"@"+n.File] {
				seenNote[n.Table+"@"+n.File] = true
				res.TableNotes = append(res.TableNotes, n)
			}
		}
		seed := res.Seeds[i].Name
		for _, lv := range r.Levels {
			for _, f := range lv.Funcs {
				k := f.Func + "@" + f.File
				d := merged[k]
				via := f.Via
				if d == nil || lv.Depth < d.Depth {
					changes := []string{}
					if d != nil {
						changes = d.Changes
					}
					d = &DiffFunc{Func: f.Func, File: f.File, Line: f.Line, Depth: lv.Depth, From: []string{via}, How: f.How,
						CallLine: f.CallLine, Changes: changes, Table: f.Table, Entry: f.Entry, PointerOnly: f.PointerOnly, Cond: f.Cond}
					merged[k] = d
				} else if lv.Depth == d.Depth && len(d.From) < 5 && !hasString(d.From, via) {
					d.From = append(d.From, via)
				}
				if len(d.Changes) < 5 && !hasString(d.Changes, seed) {
					d.Changes = append(d.Changes, seed)
				}
			}
		}
	}
	for _, d := range merged {
		res.Funcs = append(res.Funcs, *d)
	}
	sort.Slice(res.Funcs, func(i, j int) bool {
		a, b := res.Funcs[i], res.Funcs[j]
		if a.Depth != b.Depth {
			return a.Depth < b.Depth
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Func < b.Func
	})
	dirs := map[string]int{}
	for _, f := range res.Funcs {
		if !f.Table {
			dirs[topDirs(f.File, 2)]++
		}
	}
	for d, n := range dirs {
		res.ByDir = append(res.ByDir, DirCount{Dir: d, Funcs: n})
	}
	sort.Slice(res.ByDir, func(i, j int) bool {
		if res.ByDir[i].Funcs != res.ByDir[j].Funcs {
			return res.ByDir[i].Funcs > res.ByDir[j].Funcs
		}
		return res.ByDir[i].Dir < res.ByDir[j].Dir
	})
	if len(res.ByDir) > 15 {
		res.ByDir = res.ByDir[:15]
	}
	for _, h := range headers {
		r, err := e.Includers(ctx, h, 3)
		if err != nil {
			continue
		}
		res.Headers = append(res.Headers, HeaderReach{Header: h, Sources: r.Sources, Files: r.Total, Capped: r.Truncated})
	}
	switch {
	case len(res.Missing) > 0 && len(res.Files) == 0 && len(res.Deleted) == 0:
		res.Hint = "none of the files in the diff are under the root; run it from the tree the diff was made in, or pass --root"
	case len(res.Seeds) == 0:
		res.Hint = "the changed lines are in no function, #define or declaration that could be named (comments, blank lines?)"
	case res.Truncated:
		res.Hint = "some lists were capped, so this is a lower bound; lower --depth or split the diff"
	case len(res.Deleted) > 0:
		res.Hint = "deleted files are not in the tree: their functions, macros and types were taken from the removed lines and searched by name in what remains; what the deleted bodies did is not read"
	}
	return res, nil
}

var (
	// 消したファイルの、ファイルの範囲の型の名前（struct X {、typedef ... X;、} X;）
	reDiffTag     = regexp.MustCompile(`^\s*(?:typedef\s+)?(?:struct|union|enum)\s+([A-Za-z_]\w*)\s*(?:\{|$)`)
	reDiffTypedef = regexp.MustCompile(`^\s*(?:typedef\b.*[\s*]|\}\s*)([A-Za-z_]\w*)\s*(?:\[[^\]]*\]\s*)?;`)
)

// deletedSeeds は消したファイルの消した行から起点を拾う。関数は丸ごと消えた範囲、
// 関数の外は #define・型・プロトタイプ。ファイルはもう無いので行番号は付けない。
func deletedSeeds(c *fileChange) []Seed {
	var out []Seed
	seen := map[string]bool{}
	add := func(name string) {
		if name == "" || seen[name] || cKeyword[name] {
			return
		}
		seen[name] = true
		out = append(out, Seed{Name: name, File: c.path, Kind: "removed"})
	}
	lines := c.oldText
	inFunc := make([]bool, len(lines)+1)
	for _, fr := range search.FunctionRanges(lines) {
		if fr.Table {
			continue
		}
		add(fr.Name)
		for i := fr.Start; i <= fr.End && i <= len(lines); i++ {
			inFunc[i] = true
		}
	}
	for i, t := range lines {
		if inFunc[i+1] {
			continue
		}
		if m := reDiffDefine.FindStringSubmatch(t); m != nil {
			add(m[1])
		} else if m := reDiffTag.FindStringSubmatch(t); m != nil {
			add(m[1])
		} else if m := reDiffTypedef.FindStringSubmatch(t); m != nil {
			add(m[1])
		} else if m := reDiffProto.FindStringSubmatch(strings.TrimSpace(t)); m != nil {
			add(m[1])
		}
	}
	return out
}

// locateDiffPath は差分のパスを、ツリーのファイルに当てる。差分を作った場所と root が
// 違うことがあるので、そのまま → 末尾が合うもの、の順に探す。
func (e *Engine) locateDiffPath(p string) (rel, abs string, ok bool) {
	try := []string{p}
	parts := strings.Split(p, "/")
	for i := 1; i < len(parts); i++ {
		try = append(try, strings.Join(parts[i:], "/"))
	}
	for _, t := range try {
		a := e.Abs(t)
		if fi, err := os.Stat(a); err == nil && !fi.IsDir() {
			return e.Rel(a), a, true
		}
	}
	return "", "", false
}

func hasString(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
