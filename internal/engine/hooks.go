package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- hooks ----

// 関数の外の関数ポインタの変数（フック。postgres の ExecutorRun_hook、planner_hook）を
// 並べ、それぞれを宣言した所、通して呼ぶ所、関数を入れる所を返す。プラグインは
// `prev = X_hook; X_hook = mine;` と前の値を取っておいてから自分の関数を入れるので、
// 前の値を取る所も出す。変数は ctags の表（型が関数ポインタの typedef か `(*name)(...)`）
// から、使う所はツリー全体を ripgrep で 1 回なめて集める（名前ごとに索引を引くと、
// Linux の数百の変数で終わらない）。

// HookSite はフックを呼ぶ・入れる・前の値を取る行の 1 つ。
type HookSite struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Func string `json:"func,omitempty"` // 囲む関数（関数の外の初期化なら空）
	Text string `json:"text"`
	// Value は、入れる行では入れた値（関数の名前、NULL、別の変数）、前の値を取る行では
	// それを受け取った変数
	Value string   `json:"value,omitempty"`
	When  []string `json:"when,omitempty"`
	Cond  *Cond    `json:"cond,omitempty"`
}

// Hook は関数ポインタの変数 1 つ。Calls / Sets / Saves は最初の hookSiteMax 件で、
// 総数は NCalls / NSets / NSaves。
type Hook struct {
	Name   string     `json:"name"`
	Type   string     `json:"type"`
	File   string     `json:"file"`
	Line   int        `json:"line"`
	Static bool       `json:"static,omitempty"`
	Decls  []Loc      `json:"decls,omitempty"` // extern の宣言
	Calls  []HookSite `json:"calls"`
	Sets   []HookSite `json:"sets"`
	Saves  []HookSite `json:"saves,omitempty"`
	NCalls int        `json:"n_calls"`
	NSets  int        `json:"n_sets"`
	NSaves int        `json:"n_saves,omitempty"`
	// Uses はそのほかの使用（`if (X_hook)` の確かめ、引数に渡す、表に入れる）の行の数
	Uses int `json:"uses"`
}

type HooksResult struct {
	Scope string `json:"scope"`
	Hooks []Hook `json:"hooks"`
	// Unused は宣言だけで、ツリーの中では呼ぶ所も入れる所もほかの使用も見つからない変数の名前
	Unused    []string `json:"unused,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Elapsed   string   `json:"elapsed,omitempty"`
	Hint      string   `json:"hint,omitempty"`
}

const (
	hookSiteMax   = 20
	hookBatch     = 300    // 1 回の ripgrep に渡す名前の数（コマンド行の長さ）
	hookLineMax   = 200000 // 読むヒットの行の上限
	hookNamesMax  = 3000   // 扱う変数の上限
	hookTimeLimit = 30 * time.Second
)

// Hooks は scope（ディレクトリかファイル。空なら root）で宣言した関数ポインタの変数を
// 並べる。呼ぶ所と入れる所はツリー全体から探す（static な変数はそのファイルの中だけ）。
func (e *Engine) Hooks(ctx context.Context, scope string) (HooksResult, error) {
	t0 := time.Now()
	ctx, cancel := context.WithTimeout(ctx, hookTimeLimit)
	defer cancel()
	abs := e.Root
	if scope != "" {
		abs = e.Abs(scope)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return HooksResult{}, errors.New("no such directory or file under the root: " + scope)
	}
	rel := e.Rel(abs)
	if rel == "" {
		rel = "."
	}
	res := HooksResult{Scope: rel, Hooks: []Hook{}}
	if !search.CtagsIndexed(e.Root) {
		return res, errors.New("hooks reads the variables from the ctags index; run `index` first")
	}
	keep := func(f string) bool {
		if !fi.IsDir() {
			return exactFile(f, abs)
		}
		r := e.Rel(f)
		return rel == "." || r == rel || strings.HasPrefix(r, rel+"/")
	}
	vars, err := search.CtagsFuncPtrVars(e.Root, keep)
	if err != nil {
		return res, err
	}
	// 同じ変数が複数の tags の行に出ることがある（#if の両側の定義）。最初の 1 つにする
	sort.SliceStable(vars, func(i, j int) bool {
		if vars[i].Name != vars[j].Name {
			return vars[i].Name < vars[j].Name
		}
		if vars[i].File != vars[j].File {
			return vars[i].File < vars[j].File
		}
		return vars[i].Line < vars[j].Line
	})
	type hookAt struct {
		h       *Hook
		absFile string
	}
	var hooks []*Hook
	global := map[string]*hookAt{}            // 名前 → ファイルの外から見える変数
	static := map[string]map[string]*hookAt{} // 名前 → ファイル → static な変数
	for _, v := range vars {
		if len(hooks) >= hookNamesMax {
			res.Truncated = true
			break
		}
		if v.Static {
			if static[v.Name] == nil {
				static[v.Name] = map[string]*hookAt{}
			}
			if static[v.Name][v.File] != nil {
				continue
			}
			h := &Hook{Name: v.Name, Type: v.Type, File: e.Rel(v.File), Line: v.Line, Static: true}
			static[v.Name][v.File] = &hookAt{h, v.File}
			hooks = append(hooks, h)
			continue
		}
		if global[v.Name] != nil {
			continue
		}
		h := &Hook{Name: v.Name, Type: v.Type, File: e.Rel(v.File), Line: v.Line}
		global[v.Name] = &hookAt{h, v.File}
		hooks = append(hooks, h)
	}
	names := map[string]bool{}
	for _, h := range hooks {
		names[h.Name] = true
	}
	var list []string
	for n := range names {
		list = append(list, n)
	}
	sort.Strings(list)

	var notes []*HookSite
	add := func(dst *[]HookSite, n *int, s HookSite) {
		*n++
		if len(*dst) < hookSiteMax {
			*dst = append(*dst, s)
		}
	}
	type localKey struct {
		file  string
		start int
		name  string
	}
	localMemo := map[localKey]bool{}
	seen := map[string]bool{} // 同じ行を 2 度数えない（名前の束が重なったとき）
	lines := 0
	for b := 0; b < len(list) && ctx.Err() == nil; b += hookBatch {
		batch := list[b:min(b+hookBatch, len(list))]
		quoted := make([]string, len(batch))
		for i, n := range batch {
			quoted[i] = regexp.QuoteMeta(n)
		}
		matches, err := search.Search(ctx, search.Options{
			Pattern: strings.Join(quoted, "|"), Dir: e.Root, CaseSensitive: true, Regex: true, WordRegexp: true,
			FileGlob: sourceGlob, ContextLines: -1,
		})
		if err != nil {
			return res, err
		}
		reName := regexp.MustCompile(`\b(?:` + strings.Join(quoted, "|") + `)\b`)
		for _, m := range matches {
			if lines++; lines > hookLineMax {
				res.Truncated = true
				break
			}
			file := m.File
			if !filepath.IsAbs(file) {
				file = filepath.Join(e.Root, file)
			}
			file = filepath.Clean(file)
			key := file + ":" + strconv.Itoa(m.Line)
			src, err := search.CachedLines(file)
			if err != nil || m.Line < 1 || m.Line > len(src) {
				continue
			}
			code := search.CodeLines(src)[m.Line-1]
			done := map[string]bool{}
			for _, loc := range reName.FindAllStringIndex(code, -1) {
				name := code[loc[0]:loc[1]]
				if done[name] || seen[key+":"+name] {
					continue
				}
				// メンバー（`p->planner_hook`）は別のもの
				if before := strings.TrimRight(code[:loc[0]], " \t"); strings.HasSuffix(before, ".") || strings.HasSuffix(before, "->") {
					continue
				}
				done[name] = true
				seen[key+":"+name] = true
				var at *hookAt
				if byFile := static[name]; byFile != nil {
					for f, ha := range byFile {
						if exactFile(f, file) {
							at = ha
						}
					}
				}
				if at == nil {
					at = global[name]
				}
				if at == nil {
					continue
				}
				h := at.h
				isDef := exactFile(at.absFile, file) && m.Line == h.Line
				fn, start := "", 0
				for _, fr := range search.CachedFunctionRanges(file) {
					if fr.Start <= m.Line && m.Line <= fr.End {
						fn, start = fr.Name, fr.Start
					}
				}
				if fn != "" {
					lk := localKey{file, start, name}
					local, ok := localMemo[lk]
					if !ok {
						local = scopeAt(file, m.Line).isLocal(name)
						localMemo[lk] = local
					}
					if local {
						continue // 同じ名前のローカル変数か引数
					}
				}
				site := HookSite{File: e.Rel(file), Line: m.Line, Func: fn, Text: strings.TrimSpace(src[m.Line-1])}
				role := false
				if fn == "" {
					if !isDef && reExternWord.MatchString(code) {
						h.Decls = append(h.Decls, Loc{File: site.File, Line: site.Line})
						continue
					}
				} else if ptrVarCallRe(name).MatchString(code) {
					add(&h.Calls, &h.NCalls, site)
					role = true
				}
				if v, ok := hookSetValue(code, name); ok && (fn != "" || isDef) {
					if !isDef || !isNullValue(v) {
						s := site
						s.Value = v
						add(&h.Sets, &h.NSets, s)
					}
					role = true
				}
				if fn != "" {
					for _, to := range hookSavedInto(code, name) {
						s := site
						s.Value = to
						add(&h.Saves, &h.NSaves, s)
						role = true
					}
				}
				// 関数の外の行（struct の同じ名前のメンバーの宣言など）は使用に数えない
				if !role && fn != "" {
					h.Uses++
				}
			}
		}
		if res.Truncated {
			break
		}
	}
	if ctx.Err() != nil {
		res.Truncated = true
	}
	for _, h := range hooks {
		for _, xs := range [][]HookSite{h.Calls, h.Sets, h.Saves} {
			for i := range xs {
				notes = append(notes, &xs[i])
			}
		}
	}
	locs := make([]Loc, len(notes))
	for i, s := range notes {
		locs[i] = Loc{File: s.File, Line: s.Line}
	}
	var g guardCache
	for i, c := range e.condNotes(context.WithoutCancel(ctx), locs) {
		notes[i].Cond = c
		if notes[i].Func != "" {
			notes[i].When = g.at(e.Abs(notes[i].File), notes[i].Line)
		}
	}
	for _, h := range hooks {
		if h.NCalls == 0 && h.NSets == 0 && h.NSaves == 0 && h.Uses == 0 {
			res.Unused = append(res.Unused, h.Name)
			continue
		}
		if h.Calls == nil {
			h.Calls = []HookSite{}
		}
		if h.Sets == nil {
			h.Sets = []HookSite{}
		}
		res.Hooks = append(res.Hooks, *h)
	}
	res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
	res.Hint = "variables come from the ctags index (a function-pointer typedef or (*name)(...)); calls and sets are searched over the whole tree by name, so assignments made outside the tree (a plugin) and copies through another pointer are not seen; `targets NAME` lists the functions stored, `callers NAME` the calls"
	if res.Truncated {
		res.Hint = "stopped early (" + strconv.Itoa(hookNamesMax) + " variables, " + strconv.Itoa(hookLineMax) + " lines or 30s), so the lists are partial; pass a smaller directory. " + res.Hint
	}
	return res, nil
}

func isNullValue(v string) bool {
	return v == "NULL" || v == "0" || v == "nullptr" || v == "((void*)0)"
}

var reExternWord = regexp.MustCompile(`\bextern\b`)

// reHookCast は値の前のキャスト（`(hook_type) f`）。
var reHookCast = regexp.MustCompile(`^\(\s*[A-Za-z_][\w\s\*]*\)\s*`)

// hookSetValue は code の行で name に値を入れていれば、その値を返す（`name = f;`、
// `T name = f;`、`name = &f;`）。比べる `==` は除く。
func hookSetValue(code, name string) (string, bool) {
	// 宣言の初期化（`int (* const name)(int i) = f;`）は、名前の後ろに `)(引数)` が挟まる
	re := regexp.MustCompile(`(?:^|[^\w.>])` + regexp.QuoteMeta(name) + `\s*(?:\)\s*\([^()]*\)\s*)?=([^=][^;,)]*)`)
	m := re.FindStringSubmatch(code)
	if m == nil {
		return "", false
	}
	v := strings.TrimSpace(m[1])
	v = strings.TrimSpace(reHookCast.ReplaceAllString(v, ""))
	v = strings.TrimSpace(strings.TrimPrefix(v, "&"))
	return clipText(strings.Join(strings.Fields(v), " "), 60), v != ""
}

// hookSavedInto は code の行で name の値を別の変数へ取っている所の、受け取る変数を返す
// （`prev_ExecutorRun = ExecutorRun_hook;`）。
func hookSavedInto(code, name string) []string {
	re := regexp.MustCompile(`([A-Za-z_]\w*(?:\s*(?:->|\.)\s*[A-Za-z_]\w*)*)\s*=\s*(?:\([^()]*\)\s*)?` + regexp.QuoteMeta(name) + `\s*(?:;|,|\)|$)`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(code, -1) {
		to := strings.Join(strings.Fields(m[1]), "")
		if to != name && !cKeyword[to] {
			out = append(out, to)
		}
	}
	return out
}
