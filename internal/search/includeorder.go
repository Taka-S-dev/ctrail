package search

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// #include <x.h> の探し方（-I の順）。分かっていれば、同じ名前のヘッダーが複数あっても
// コンパイラと同じ順で 1 つに決まる（近さで選んだ推測ではない）。
//
// 順は次の順に探す:
//  1. .ctrail/config.json の "include": ["include", "arch/x86/include", ...]
//  2. root か build/ の compile_commands.json の -I（-iquote、-isystem も）の並び
//  3. よくある形: Linux カーネル（Kconfig と include/linux がある）は include を
//     include/uapi より先に、src/include のあるツリーは src/include
// どれも無ければ分からない（今まで通り近さで選び、推測と言う）。

// IncludeOrder はツリーのヘッダーの探し方。
type IncludeOrder struct {
	// Dirs は root からの相対（/ 区切り）の、-I の順のディレクトリ
	Dirs []string `json:"dirs,omitempty"`
	// Source は順の出どころ（"config.json"、"compile_commands.json"、"auto: ..."）。空なら分からない
	Source string `json:"source,omitempty"`
	// File は compile_commands.json を読んだときの、その道（root からの相対）
	File string `json:"file,omitempty"`
	// Defines と Undefs は compile_commands.json のどの項目にも同じ値で出てくる -D と -U
	Defines []string `json:"defines,omitempty"`
	Undefs  []string `json:"undefs,omitempty"`
	// Entries は compile_commands.json の項目の数
	Entries int `json:"entries,omitempty"`
	// Err は読めなかった理由（読めなければ順は使わない）
	Err string `json:"error,omitempty"`
}

// Key は順の中身の印（控えを分けるのに使う）。
func (o IncludeOrder) Key() string { return strings.Join(o.Dirs, "\x00") }

type includeOrderEntry struct {
	order IncludeOrder
	stamp string
}

var (
	_includeOrderMu    sync.Mutex
	_includeOrderCache = map[string]includeOrderEntry{}
)

// includeOrderInputs は順を決めるのに読むファイル（1 つ目は config.json、残りは
// compile_commands.json の候補）。ツリーの中のリンクがツリーの外を指す候補（build が外への
// リンク）は、調べも読みもしない。
func includeOrderInputs(root string) []string {
	out := []string{stateFile(root, "config.json")}
	for _, rel := range []string{"compile_commands.json", "build/compile_commands.json"} {
		if p, ok := TreeFile(root, rel); ok {
			out = append(out, p)
		}
	}
	return out
}

func includeOrderStamp(root string) string {
	var b strings.Builder
	for _, p := range includeOrderInputs(root) {
		if fi, err := os.Stat(p); err == nil {
			b.WriteString(strconv.FormatInt(fi.ModTime().UnixNano(), 36) + "/" + strconv.FormatInt(fi.Size(), 36))
		}
		b.WriteByte('|')
	}
	return b.String()
}

// IncludeOrderFor は root のヘッダーの探し方を返す。読むファイルが変わらなければ控えを使う。
func IncludeOrderFor(root string) IncludeOrder {
	stamp := includeOrderStamp(root)
	_includeOrderMu.Lock()
	if e, ok := _includeOrderCache[root]; ok && e.stamp == stamp {
		_includeOrderMu.Unlock()
		return e.order
	}
	_includeOrderMu.Unlock()
	o := loadIncludeOrder(root)
	_includeOrderMu.Lock()
	if len(_includeOrderCache) > 20 {
		_includeOrderCache = map[string]includeOrderEntry{}
	}
	_includeOrderCache[root] = includeOrderEntry{order: o, stamp: stamp}
	_includeOrderMu.Unlock()
	return o
}

func loadIncludeOrder(root string) IncludeOrder {
	var o IncludeOrder
	if data, err := os.ReadFile(stateFile(root, "config.json")); err == nil {
		var cfg struct {
			Include []string `json:"include"`
		}
		if json.Unmarshal(data, &cfg) == nil && len(cfg.Include) > 0 {
			o.Dirs = cleanIncludeDirs(root, cfg.Include, root)
			o.Source = ".ctrail/config.json"
		}
	}
	for _, p := range includeOrderInputs(root)[1:] {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		cc := readCompileCommands(root, p)
		if cc.Err != "" {
			if o.Source == "" {
				o.Err = cc.Err
				o.File = cc.File
			}
			break
		}
		// -D と -U は config.json の順があっても使う（順は config.json が勝つ）
		o.Defines, o.Undefs, o.Entries, o.File = cc.Defines, cc.Undefs, cc.Entries, cc.File
		if o.Source == "" && len(cc.Dirs) > 0 {
			o.Dirs, o.Source = cc.Dirs, cc.File
		}
		break
	}
	if o.Source == "" {
		if dirs, what := autoIncludeOrder(root); len(dirs) > 0 {
			o.Dirs, o.Source = dirs, "auto: "+what
		}
	}
	return o
}

// autoIncludeOrder はよくあるツリーの形から順を決める。
func autoIncludeOrder(root string) ([]string, string) {
	// ツリーの中のリンクがツリーの外を指すディレクトリは調べない（TreeFile）
	isDir := func(rel string) bool {
		p, ok := TreeFile(root, rel)
		if !ok {
			return false
		}
		fi, err := os.Stat(p)
		return err == nil && fi.IsDir()
	}
	kerr := os.ErrNotExist
	if p, ok := TreeFile(root, "Kconfig"); ok {
		_, kerr = os.Stat(p)
	}
	if kerr == nil && isDir("include/linux") {
		// Kbuild の順: arch/$ARCH/include、include、arch/$ARCH/include/uapi、include/uapi。
		// arch が 1 つだけのときだけ、その arch を入れる（どの arch でビルドするかは分からない）
		var arch []string
		// arch が無いか、ツリーの外へのリンクなら読まない
		var es []os.DirEntry
		if isDir("arch") {
			es, _ = os.ReadDir(filepath.Join(root, "arch"))
		}
		for _, en := range es {
			if en.IsDir() && isDir("arch/"+en.Name()+"/include") {
				arch = append(arch, en.Name())
			}
		}
		var dirs []string
		if len(arch) == 1 {
			dirs = append(dirs, "arch/"+arch[0]+"/include")
		}
		dirs = append(dirs, "include")
		if len(arch) == 1 && isDir("arch/"+arch[0]+"/include/uapi") {
			dirs = append(dirs, "arch/"+arch[0]+"/include/uapi")
		}
		if isDir("include/uapi") {
			dirs = append(dirs, "include/uapi")
		}
		return dirs, "Linux kernel layout"
	}
	if isDir("src/include") {
		return []string{"src/include"}, "src/include"
	}
	return nil, ""
}

// cleanIncludeDirs は -I のディレクトリを root からの相対（/ 区切り）にそろえる。base は
// 相対の道の起点。root の外のものと、同じものの 2 つ目は落とす。
func cleanIncludeDirs(root string, dirs []string, base string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		// 道はツリーの中のファイルの文字。UNC やデバイスの道と root の外の道は使わない
		// （ここではファイルを調べないが、後で使う人のために root の中だけを残す）
		if isUNCOrDevicePath(d) {
			continue
		}
		abs := d
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(base, filepath.FromSlash(d))
		}
		abs = filepath.Clean(abs)
		if !inTreeText(root, abs) {
			continue
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			rel = ""
		}
		if seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	return out
}

// compileCommand は compile_commands.json の 1 項目。
type compileCommand struct {
	Directory string   `json:"directory"`
	Command   string   `json:"command"`
	Arguments []string `json:"arguments"`
	File      string   `json:"file"`
}

// readCompileCommands は compile_commands.json から -I の順と、どの項目にも同じ値で
// 出てくる -D / -U を読む。-I の順は項目ごとに違いうるので、最初に出てきた順に並べる。
func readCompileCommands(root, p string) IncludeOrder {
	o := IncludeOrder{File: filepath.ToSlash(p)}
	if rel, err := filepath.Rel(root, p); err == nil {
		o.File = filepath.ToSlash(rel)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		o.Err = err.Error()
		return o
	}
	var cmds []compileCommand
	if err := json.Unmarshal(data, &cmds); err != nil {
		o.Err = "not a compile_commands.json: " + err.Error()
		return o
	}
	o.Entries = len(cmds)
	var dirs []string
	seenDir := map[string]bool{}
	var common map[string]string // 名前 → 値（-U は "\x00undef"）
	for i, c := range cmds {
		args := c.Arguments
		if len(args) == 0 {
			args = splitCommandLine(c.Command)
		}
		base := c.Directory
		if base == "" || !filepath.IsAbs(base) {
			base = filepath.Join(filepath.Dir(p), base)
		}
		mine := map[string]string{}
		for k := 0; k < len(args); k++ {
			a := args[k]
			flagArg := func(prefix string) (string, bool) {
				if a == prefix && k+1 < len(args) {
					k++
					return args[k], true
				}
				if strings.HasPrefix(a, prefix) && len(a) > len(prefix) {
					return a[len(prefix):], true
				}
				return "", false
			}
			if v, ok := flagArg("-I"); ok {
				addDir(&dirs, seenDir, root, v, base)
				continue
			}
			if v, ok := flagArg("-iquote"); ok {
				addDir(&dirs, seenDir, root, v, base)
				continue
			}
			if v, ok := flagArg("-isystem"); ok {
				addDir(&dirs, seenDir, root, v, base)
				continue
			}
			if v, ok := flagArg("-D"); ok {
				name, val, _ := strings.Cut(v, "=")
				mine[name] = val
				continue
			}
			if v, ok := flagArg("-U"); ok {
				mine[v] = "\x00undef"
			}
		}
		if i == 0 {
			common = mine
			continue
		}
		for n, v := range common {
			if w, ok := mine[n]; !ok || w != v {
				delete(common, n)
			}
		}
	}
	o.Dirs = dirs
	for n, v := range common {
		if !reMacroName.MatchString(n) {
			continue
		}
		if v == "\x00undef" {
			o.Undefs = append(o.Undefs, n)
			continue
		}
		if v == "" {
			o.Defines = append(o.Defines, n)
		} else {
			o.Defines = append(o.Defines, n+"="+v)
		}
	}
	sort.Strings(o.Defines)
	sort.Strings(o.Undefs)
	return o
}

func addDir(dirs *[]string, seen map[string]bool, root, d, base string) {
	for _, r := range cleanIncludeDirs(root, []string{d}, base) {
		if !seen[r] {
			seen[r] = true
			*dirs = append(*dirs, r)
		}
	}
}

// splitCommandLine はコマンドの行を、引用符を見て引数に分ける（シェルの展開はしない）。
func splitCommandLine(s string) []string {
	var out []string
	var cur strings.Builder
	quote := byte(0)
	has := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			} else {
				cur.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote, has = c, true
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			has = true
		case c == ' ' || c == '\t' || c == '\n':
			if has {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteByte(c)
			has = true
		}
	}
	if has {
		out = append(out, cur.String())
	}
	return out
}

// pickByOrder は -I の順で included を探し、最初に見つかったヘッダーを返す。順が無いか、
// どのディレクトリにも無ければ false。
func (x headerSuffixIndex) pickByOrder(included string, dirs []string) (string, bool) {
	if len(dirs) == 0 {
		return "", false
	}
	cands := x[included]
	if len(cands) == 0 {
		return "", false
	}
	for _, d := range dirs {
		want := path.Clean(path.Join(d, included))
		for _, c := range cands {
			if c == want {
				return c, true
			}
		}
	}
	return "", false
}

// includeOrderKey は取り込みの控えを順ごとに分ける印（順が変われば控えを捨てる）。
func includeOrderKey(root string) string { return IncludeOrderFor(root).Key() }
