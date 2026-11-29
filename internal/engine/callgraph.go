package engine

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 範囲（ディレクトリかファイル）の中の呼び出しのグラフ。cycles と hubs が使う。
// 関数の定義は範囲のファイルを走査して集め、呼び出しの名前は範囲の中の定義にだけ
// つなぐ（範囲の外の関数とマクロは数えない）。索引は引かないので、大きなツリーでも
// 数秒で作れる。関数ポインタを通す呼び出しとマクロが作る呼び出しは辺にならない。

const (
	graphMaxFiles  = 20000
	graphMaxFuncs  = 80000
	graphBudget    = 30 * time.Second
	graphWorkers   = 8
	graphFileBytes = 4 << 20 // 生成された巨大なファイルは読まない
)

// cgFunc はグラフの関数1つ。
type cgFunc struct {
	Name   string
	File   string // root からの相対
	Line   int    // 名前のある行
	Static bool
	header bool
}

// cgCall は呼び出し1つ（to は funcs の添字）。
type cgCall struct {
	to       int
	callLine int
	text     string
}

type callGraph struct {
	scope     string // root からの相対（root そのものなら "."）
	files     int
	funcs     []cgFunc
	calls     [][]cgCall // funcs と同じ添字。同じ行き先は最初の呼び出しだけ
	truncated bool
}

// scopeFiles は scope（ディレクトリかファイル。空なら root）の下の C/C++ のファイル。
func (e *Engine) scopeFiles(scope string) (string, []string, bool, error) {
	abs := e.Root
	if scope != "" {
		abs = e.Abs(scope)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", nil, false, err
	}
	rel := e.Rel(abs)
	if rel == "" {
		rel = "."
	}
	if !fi.IsDir() {
		return rel, []string{abs}, false, nil
	}
	var files []string
	capped := false
	_ = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		// リンク（Windows のジャンクションも）は辿らない。クローンしたリポジトリの中のリンクは
		// ツリーの外やネットワークの共有を指していることがあり、開くと資格情報を送ってしまう
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil
		}
		if d.IsDir() {
			if p != abs && strings.HasPrefix(d.Name(), ".") || search.IsExcludedDir(p) {
				return filepath.SkipDir
			}
			return nil
		}
		if isCLike(p) && !search.IsExcluded(p) {
			files = append(files, p)
		}
		if len(files) >= graphMaxFiles {
			capped = true
			return filepath.SkipAll
		}
		return nil
	})
	sort.Strings(files)
	return rel, files, capped, nil
}

// buildCallGraph は scope の中の呼び出しのグラフを作る。
func (e *Engine) buildCallGraph(ctx context.Context, scope string) (callGraph, error) {
	rel, files, capped, err := e.scopeFiles(scope)
	if err != nil {
		return callGraph{}, err
	}
	g := callGraph{scope: rel, truncated: capped}
	deadline := time.Now().Add(graphBudget)

	// ファイルごとの読み取りは独立なので並べて走らせ、結果はファイルの順に並べ直す
	type body struct {
		fn    cgFunc
		start int
		end   int
		calls []search.CalleeHit
	}
	type fileCalls struct {
		ok     bool
		lines  []string
		bodies []body
	}
	got := make([]fileCalls, len(files))
	parallel(len(files), func(i int) bool {
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		if fi, err := os.Stat(files[i]); err != nil || fi.Size() > graphFileBytes {
			return true
		}
		lines, fcs, err := search.FileCalls(files[i])
		if err != nil {
			return true
		}
		f := fileCalls{ok: true, lines: lines}
		relFile := e.Rel(files[i])
		header := !isUnitFile(files[i])
		for _, fc := range fcs {
			line := signatureNameLine(lines, fc.FuncRange)
			f.bodies = append(f.bodies, body{
				fn:    cgFunc{Name: fc.Name, File: relFile, Line: line, Static: isStaticIn(lines, line), header: header},
				start: fc.Start, end: fc.End, calls: fc.Calls,
			})
		}
		got[i] = f
		return true
	}, func() { g.truncated = true })

	type pending struct {
		lines []string
		body
	}
	var bodies []pending
	byName := map[string][]int{}
	for _, f := range got {
		if !f.ok {
			continue
		}
		g.files++
		for _, b := range f.bodies {
			if len(g.funcs) >= graphMaxFuncs {
				g.truncated = true
				break
			}
			byName[b.fn.Name] = append(byName[b.fn.Name], len(g.funcs))
			g.funcs = append(g.funcs, b.fn)
			bodies = append(bodies, pending{lines: f.lines, body: b})
		}
	}

	// 呼び出しの名前を定義につなぐ。引数・ローカル変数かの確かめ（正規表現）が重いので並べる
	g.calls = make([][]cgCall, len(g.funcs))
	var mu sync.Mutex
	matchers := map[string]localMatcher{}
	matcher := func(name string) localMatcher {
		mu.Lock()
		defer mu.Unlock()
		m, ok := matchers[name]
		if !ok {
			m = newLocalMatcher(name)
			matchers[name] = m
		}
		return m
	}
	parallel(len(bodies), func(i int) bool {
		b := bodies[i]
		from := g.funcs[i]
		seen := map[int]bool{}
		sc := funcScope{lines: b.lines, start: b.start, end: b.end}
		var out []cgCall
		for _, h := range b.calls {
			if h.Indirect {
				continue
			}
			to := graphResolve(g.funcs, byName[h.Name], from)
			if to < 0 || seen[to] {
				continue
			}
			// 引数やローカル変数の名前なら、同じ名前の関数を隠している（関数ポインタ）
			if matcher(h.Name).in(sc) {
				continue
			}
			seen[to] = true
			out = append(out, cgCall{to: to, callLine: h.CallLine, text: strings.TrimSpace(h.Text)})
		}
		g.calls[i] = out
		return true
	}, nil)
	return g, nil
}

// parallel は 0〜n-1 の work を graphWorkers 本で回す。work が false を返したら残りを
// 打ち切り、stopped を 1 回呼ぶ（時間の上限）。
func parallel(n int, work func(i int) bool, stopped func()) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	next, stop := 0, false
	for w := 0; w < graphWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				i := next
				next++
				done := stop || i >= n
				mu.Unlock()
				if done {
					return
				}
				if !work(i) {
					mu.Lock()
					if !stop && stopped != nil {
						stopped()
					}
					stop = true
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
}

// graphResolve は from の中の呼び出しが届く定義を cands（同じ名前の定義）から選ぶ。
// 同じファイルの定義が勝ち、ほかのファイルの static には届かない（ヘッダーの static
// inline は取り込む側から見える）。外部リンケージの定義が複数あれば近いものを選ぶ。
func graphResolve(funcs []cgFunc, cands []int, from cgFunc) int {
	best, bestRank := -1, 0
	for _, c := range cands {
		f := funcs[c]
		if f.File == from.File {
			return c
		}
		if f.Static && !f.header {
			continue
		}
		r := rankDef("func", f.File, from.File)
		if best < 0 || r > bestRank {
			best, bestRank = c, r
		}
	}
	return best
}

// graphKeys は関数の表示名。同じ名前の定義が範囲に複数あれば name@file にする。
func (g callGraph) graphKeys() []string {
	count := map[string]int{}
	for _, f := range g.funcs {
		count[f.Name]++
	}
	keys := make([]string, len(g.funcs))
	for i, f := range g.funcs {
		keys[i] = f.Name
		if count[f.Name] > 1 {
			keys[i] = f.Name + "@" + f.File
		}
	}
	return keys
}
