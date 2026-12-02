package search

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/proc"
)

// headerIndexCache はディレクトリごとのヘッダサフィックスインデックスのキャッシュ。
// 新しいヘッダーはツリーを歩き直すまで見えないので数分で捨てる。索引を作り直したとき
// （世代が変わる）と除外の設定を変えたときは、期限の前でも捨てる。
type headerIndexEntry struct {
	index     headerSuffixIndex
	expiresAt time.Time
	gen       uint64
	excl      string
}

type headerIndexInflight struct {
	done chan struct{}
	idx  headerSuffixIndex
}

var (
	_headerIndexMu       sync.Mutex
	_headerIndexCache    = map[string]headerIndexEntry{}
	_headerIndexInflight = map[string]*headerIndexInflight{}
)

const (
	_headerIndexTTL = 5 * time.Minute
	_headerIndexMax = 5 // ルートディレクトリ単位なので件数は少ない
)

// cachedHeaderSuffixIndex はヘッダのサフィックスインデックスをキャッシュ付きで返す。
// 同一 dir への同時呼び出しは1回の rg --files で済ませる（in-flight dedup）。
func cachedHeaderSuffixIndex(ctx context.Context, dir string) headerSuffixIndex {
	gen, excl := IndexGen(dir), excludeFingerprint(dir)
	_headerIndexMu.Lock()
	if e, ok := _headerIndexCache[dir]; ok && time.Now().Before(e.expiresAt) && e.gen == gen && e.excl == excl {
		_headerIndexMu.Unlock()
		return e.index
	}
	if inf, ok := _headerIndexInflight[dir]; ok {
		_headerIndexMu.Unlock()
		<-inf.done
		return inf.idx
	}
	inf := &headerIndexInflight{done: make(chan struct{})}
	_headerIndexInflight[dir] = inf
	_headerIndexMu.Unlock()

	// 表は呼び出した全員で共有する。1 人の要求が取り消されて rg が途中で止まると、欠けた表が
	// 数分残り、その間の <...> の解決が実行ごとに変わる。取り消しは表作りに伝えず、
	// rg が失敗したときは控えない
	idx, complete := buildHeaderSuffixIndex(context.WithoutCancel(ctx), dir)
	inf.idx = idx

	_headerIndexMu.Lock()
	if !complete {
		delete(_headerIndexInflight, dir)
		_headerIndexMu.Unlock()
		close(inf.done)
		return inf.idx
	}
	if len(_headerIndexCache) >= _headerIndexMax {
		// 期限切れ優先、なければ任意の1件を削除
		deleted := false
		for k, v := range _headerIndexCache {
			if time.Now().After(v.expiresAt) {
				delete(_headerIndexCache, k)
				deleted = true
				break
			}
		}
		if !deleted {
			for k := range _headerIndexCache {
				delete(_headerIndexCache, k)
				break
			}
		}
	}
	_headerIndexCache[dir] = headerIndexEntry{index: inf.idx, expiresAt: time.Now().Add(_headerIndexTTL), gen: gen, excl: excl}
	delete(_headerIndexInflight, dir)
	_headerIndexMu.Unlock()
	close(inf.done)
	return inf.idx
}

// IncludeNode はインクルードグラフのノード（ファイル）。
type IncludeNode struct {
	ID    string `json:"id"`    // dir からの相対パス
	Label string `json:"label"` // ファイル名のみ
	// Heuristic は、同じ名前のヘッダーが複数あり、近さで 1 つを選んだこと。
	// コンパイラが実際に使うのは -I の順で決まるので、確かな答えではない。
	// Others はそのとき選ばなかった候補
	Heuristic bool     `json:"heuristic,omitempty"`
	Others    []string `json:"others,omitempty"`
	// Lines はこのファイルを取り込む #include の行（1 始まり。同じファイルを何度も取り込めば
	// 全部）。一覧は #if を見ずに並べるが、取り込みを「確かに見える」根拠に使う側は、
	// これらの行を囲む #if を評価して、偽と決まる枝の取り込みを数えない
	Lines []int `json:"-"`
}

// headerSuffixIndex はパスサフィックスから、そのサフィックスを持つヘッダの
// 相対パス（スラッシュ区切り、昇順）を引く表。
type headerSuffixIndex map[string][]string

// pick は suffix に当たるヘッダから1つを選ぶ（choose の選んだもの）。
func (x headerSuffixIndex) pick(suffix, fromRel string) (string, bool) {
	best, _, ok := x.choose(suffix, fromRel)
	return best, ok
}

// choose は suffix に当たるヘッダから1つを選び、選ばなかった候補も返す。fromRel は
// インクルードしているファイルの相対パス（空なら近さは見ない）。同じ名前のヘッダは
// 木の中に何個もある（"config.h" など）ので、rg --files の出力順（毎回変わる）で先頭を
// 取ると答えが揺れる。インクルード元と共有するフォルダが深い順、次にパスが短い順、
// 最後に名前順で決める。
//
// これは毎回同じ答えにするための推測で、コンパイラの探索順ではない。実際に使われる
// のはビルドの -I の順で決まり、遠いフォルダのものが選ばれることもある。候補が
// 複数あったときは others に残りを返し、呼び出し側が推測だと示せるようにする。
func (x headerSuffixIndex) choose(suffix, fromRel string) (best string, others []string, ok bool) {
	cands := x[suffix]
	if len(cands) == 0 {
		return "", nil, false
	}
	if len(cands) == 1 {
		return cands[0], nil, true
	}
	fromDir := ""
	if fromRel != "" {
		fromDir = pathDirSlash(fromRel)
	}
	best = cands[0]
	bestShared := sharedDirDepth(fromDir, pathDirSlash(best))
	for _, c := range cands[1:] {
		sh := sharedDirDepth(fromDir, pathDirSlash(c))
		switch {
		case sh > bestShared:
		case sh < bestShared:
			continue
		case len(c) < len(best):
		case len(c) > len(best):
			continue
		case c < best:
		default:
			continue
		}
		best, bestShared = c, sh
	}
	for _, c := range cands {
		if c != best {
			others = append(others, c)
		}
	}
	return best, others, true
}

// pathDirSlash はスラッシュ区切りの相対パスのフォルダ部分を返す（直下なら ""）。
func pathDirSlash(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return ""
}

// sharedDirDepth は2つのフォルダ（スラッシュ区切り）が先頭から共有する段数を返す。
func sharedDirDepth(a, b string) int {
	if a == "" || b == "" {
		return 0
	}
	pa, pb := strings.Split(a, "/"), strings.Split(b, "/")
	n := 0
	for n < len(pa) && n < len(pb) && pa[n] == pb[n] {
		n++
	}
	return n
}

// buildHeaderSuffixIndex は dir 以下の全ヘッダファイルを収集し、
// パスサフィックスから相対パスを引けるインデックスを返す。
// <openssl/bio.h> → "ssl/bio.h", "bio.h" などのサフィックスで引ける。
// complete は rg が最後まで一覧を出したか（ヘッダーが無いだけなら true）。
func buildHeaderSuffixIndex(ctx context.Context, dir string) (idx headerSuffixIndex, complete bool) {
	// 候補はヘッダーと取り込み断片（srckind.go の表）。拡張子の大文字小文字は問わない
	args := []string{"--files"}
	for _, g := range includeTargetGlobs() {
		args = append(args, "--iglob", g)
	}
	args = append(args, dir)
	cmd := proc.CommandContext(ctx, "rg", args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	complete = true
	if err := cmd.Run(); errors.Is(err, exec.ErrNotFound) {
		// rg が無ければ自分で歩く。空の表を返すと <...> の #include が 1 つも解けず、
		// includes や cycles --includes が「無い」と言い切ってしまう
		return walkHeaderSuffixIndex(dir), true
	} else if err != nil {
		// 1 は「ファイルが無い」。2 は読めないファイルがあっただけでも返るので、一覧は使う
		var exitErr *exec.ExitError
		complete = errors.As(err, &exitErr) && ctx.Err() == nil
	}

	var rels []string
	scanner := bufio.NewScanner(&stdout)
	for scanner.Scan() {
		absPath := strings.TrimSpace(scanner.Text())
		relPath, err := filepath.Rel(dir, absPath)
		if err != nil {
			continue
		}
		rels = append(rels, filepath.ToSlash(relPath))
	}
	return newHeaderSuffixIndex(rels), complete
}

// walkHeaderSuffixIndex は rg を使わずにヘッダーを集めて表を作る（rg が無いとき）。
// 飛ばすフォルダは索引の鮮度を見るときと同じ（隠しフォルダ、除外、大きな依存物）。
func walkHeaderSuffixIndex(dir string) headerSuffixIndex {
	var rels []string
	WalkTreeFiles(dir, func(path string, _ fs.DirEntry) bool {
		if k := KindOf(path); (k == KindHeader || k == KindFragment) && !IsExcluded(path) {
			if rel, err := filepath.Rel(dir, path); err == nil {
				rels = append(rels, filepath.ToSlash(rel))
			}
		}
		return true
	})
	return newHeaderSuffixIndex(rels)
}

// newHeaderSuffixIndex は相対パスの一覧から表を作る。rg の出力順に依らないよう並べてから入れる。
func newHeaderSuffixIndex(rels []string) headerSuffixIndex {
	sort.Strings(rels)
	index := headerSuffixIndex{}
	for i, relPath := range rels {
		if i > 0 && rels[i-1] == relPath {
			continue
		}
		parts := strings.Split(relPath, "/")
		for i := range parts {
			suffix := strings.Join(parts[i:], "/")
			index[suffix] = append(index[suffix], relPath)
		}
	}
	return index
}

// includeChainCache は GetFileIncludes 結果の TTL キャッシュ。そのファイルを編集したら
// （印が変われば）期限の前でも読み直す。<...> の解決はヘッダーの表に依るので、
// 表と同じく索引の世代・除外の設定が変わっても捨てる。
type includeChainEntry struct {
	nodes     []IncludeNode
	expiresAt time.Time
	stamp     fileStamp
	gen       uint64
	excl      string
}

var (
	_includeChainMu    sync.Mutex
	_includeChainCache = map[string]includeChainEntry{}
)

const (
	_includeChainTTL = 5 * time.Minute
	_includeChainMax = 200
)

// GetFileIncludes は1ファイルの #include を解析して
// インクルード先のファイルリストを返す。root からの相対パスで表現する。
// "..." と <...> の両方を対象とし、<...> はプロジェクト内に存在するもののみ返す。
// 結果は TTL キャッシュされる。
func GetFileIncludes(absFile, root string) ([]IncludeNode, error) {
	key := absFile + "\x00" + root
	// 印は読む前に取る（読んでいる間に書き換わったら、次に読み直す）。-I の順が変われば
	// <...> の解決も変わるので、順も印に入れる
	stamp, gen, excl := statStamp(absFile), IndexGen(root), excludeFingerprint(root)+"\x00"+includeOrderKey(root)
	_includeChainMu.Lock()
	if e, ok := _includeChainCache[key]; ok && time.Now().Before(e.expiresAt) &&
		e.stamp == stamp && e.gen == gen && e.excl == excl {
		_includeChainMu.Unlock()
		return e.nodes, nil
	}
	_includeChainMu.Unlock()

	nodes, err := getFileIncludesImpl(absFile, root)
	if err != nil {
		return nil, err
	}
	_includeChainMu.Lock()
	if len(_includeChainCache) >= _includeChainMax {
		deleted := false
		for k, v := range _includeChainCache {
			if time.Now().After(v.expiresAt) {
				delete(_includeChainCache, k)
				deleted = true
				break
			}
		}
		if !deleted {
			for k := range _includeChainCache {
				delete(_includeChainCache, k)
				break
			}
		}
	}
	_includeChainCache[key] = includeChainEntry{nodes: nodes, expiresAt: time.Now().Add(_includeChainTTL), stamp: stamp, gen: gen, excl: excl}
	_includeChainMu.Unlock()
	return nodes, nil
}

func getFileIncludesImpl(absFile, root string) ([]IncludeNode, error) {
	lines, err := CachedLines(absFile)
	if err != nil {
		return nil, err
	}

	// <...> 解決用にヘッダインデックスを構築（TTLキャッシュ）
	headerIndex := cachedHeaderSuffixIndex(context.Background(), root)
	order := IncludeOrderFor(root).Dirs

	fileDir := filepath.Dir(absFile)
	fromRel := ""
	if r, err := filepath.Rel(root, absFile); err == nil && !strings.HasPrefix(r, "..") {
		fromRel = filepath.ToSlash(r)
	}
	seen := map[string]int{} // toRel → result の番号
	var result []IncludeNode

	// 逆向き（IncludersIndex）と同じ走査器で読む。複数行のコメントの中は数えない
	for _, d := range scanIncludeDirectives(lines) {
		toRel, others, ok := resolveInclude(d.Name, d.System, fileDir, root, fromRel, headerIndex, order)
		if !ok {
			continue
		}

		if i, ok := seen[toRel]; ok {
			result[i].Lines = append(result[i].Lines, d.Line)
			continue
		}
		seen[toRel] = len(result)
		result = append(result, IncludeNode{ID: toRel, Label: filepath.Base(toRel), Heuristic: len(others) > 0, Others: others, Lines: []int{d.Line}})
	}
	return result, nil
}

// resolveInclude は #include の名前を、root からの相対パスに解決する。
// <...> はツリーの中にあるものだけ。GetFileIncludes と IncludersIndex が同じ規則で解く。
// fromRel は取り込む側のファイル（root からの相対）。同じ名前のヘッダーが複数あるとき、
// 近いものを選ぶのに使う（headerSuffixIndex.choose）。そのときは others に選ばなかった
// 候補が入る（空でなければ、解決は推測）。order は分かっている -I の順（IncludeOrderFor）。
// その順で見つかれば、コンパイラと同じ選び方なので推測ではない。
func resolveInclude(included string, isSystem bool, fileDir, root, fromRel string, headerIndex headerSuffixIndex, order []string) (toRel string, others []string, ok bool) {
	if isSystem {
		if p, found := headerIndex.pickByOrder(filepath.ToSlash(included), order); found {
			return p, nil, true
		}
		return headerIndex.choose(filepath.ToSlash(included), fromRel)
	}
	toAbs := filepath.Clean(filepath.Join(fileDir, included))
	rel, err := filepath.Rel(root, toAbs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", nil, false
	}
	toRel = filepath.ToSlash(rel)
	// "..." も、同じフォルダに無ければコンパイラはインクルード用のフォルダ（-I）を探す。
	// postgres の "storage/bufpage.h" は src/include から。ヘッダーの末尾の表で探す
	if _, err := os.Stat(toAbs); err != nil {
		if p, found := headerIndex.pickByOrder(filepath.ToSlash(included), order); found {
			return p, nil, true
		}
		if resolved, alts, found := headerIndex.choose(filepath.ToSlash(included), fromRel); found {
			toRel, others = resolved, alts
		}
	}
	return toRel, others, true
}

// includersEntry はツリー全体の表なので、ソースの編集はファイルごとには見ない（期限で
// 捨てる）。索引の作り直しと除外の設定の変更では期限の前でも捨てる。
type includersEntry struct {
	by        map[string][]string
	guessed   map[string][]string // IncludersGuesses を参照
	expiresAt time.Time
	gen       uint64
	excl      string
}

var (
	_includersMu    sync.Mutex
	_includersCache = map[string]includersEntry{}
)

// IncludersIndex は root の下の #include をツリー全体で 1 回だけ読み、取り込み先
// （root からの相対の FileKey）→ 取り込んでいるファイル（root からの相対）の表を返す。
//
// ヘッダーごとに名前で全体を検索すると、逆向きに辿る段のヘッダーの数だけ全体を
// 読み直す（postgres の htup_details.h を 6 段辿ると 25 秒）。表は 1 回の走査で作れ、
// どの段もそこから引ける。結果はルートごとに数分だけ控える。
func IncludersIndex(ctx context.Context, root string) (map[string][]string, error) {
	e, err := includersTable(ctx, root)
	return e.by, err
}

// IncludersGuesses は IncludersIndex の表のうち、同じ名前のヘッダーが複数あって
// 近さで選んだ取り込み（推測）を返す。キーは IncluderGuessKey(取り込み先, 取り込む側)、
// 値は選ばなかった候補。
func IncludersGuesses(ctx context.Context, root string) (map[string][]string, error) {
	e, err := includersTable(ctx, root)
	return e.guessed, err
}

// IncluderGuessKey は IncludersGuesses のキー。to は IncludersIndex のキーと同じ
// 取り込み先、from は取り込む側（root からの相対）。
func IncluderGuessKey(to, from string) string { return FileKey(to) + "|" + FileKey(from) }

func includersTable(ctx context.Context, root string) (includersEntry, error) {
	gen, excl := IndexGen(root), excludeFingerprint(root)+"\x00"+includeOrderKey(root)
	order := IncludeOrderFor(root).Dirs
	_includersMu.Lock()
	if e, ok := _includersCache[root]; ok && time.Now().Before(e.expiresAt) && e.gen == gen && e.excl == excl {
		_includersMu.Unlock()
		return e, nil
	}
	_includersMu.Unlock()

	// 順向き（GetFileIncludes）と同じ走査器で読む。複数行のコメントの中は数えない
	byFile, err := readIncludeDirectives(ctx, root, includeReaderGlobs(), "include")
	if err != nil && !errors.Is(err, errNoIncludeFiles) {
		return includersEntry{}, err
	}
	headerIndex := cachedHeaderSuffixIndex(ctx, root)
	by := map[string][]string{}
	guessed := map[string][]string{}
	seen := map[string]bool{}
	for fromAbs, ds := range byFile {
		fromRel, err := filepath.Rel(root, fromAbs)
		if err != nil {
			continue
		}
		fromRel = filepath.ToSlash(fromRel)
		for _, d := range ds {
			toRel, others, ok := resolveInclude(d.Name, d.System, filepath.Dir(fromAbs), root, fromRel, headerIndex, order)
			if !ok {
				continue
			}
			if len(others) > 0 {
				guessed[IncluderGuessKey(toRel, fromRel)] = others
			}
			key := FileKey(toRel)
			if seen[key+"|"+fromRel] {
				continue
			}
			seen[key+"|"+fromRel] = true
			by[key] = append(by[key], fromRel)
		}
	}
	// ファイルは並べて読むので、取り込む側の並びは実行ごとに変わる。名前順にそろえる
	for _, froms := range by {
		sort.Strings(froms)
	}
	_includersMu.Lock()
	if len(_includersCache) >= _includeChainMax {
		_includersCache = map[string]includersEntry{}
	}
	e := includersEntry{by: by, guessed: guessed, expiresAt: time.Now().Add(_includeChainTTL), gen: gen, excl: excl}
	_includersCache[root] = e
	_includersMu.Unlock()
	return e, nil
}

// GetIncludedBy はファイル名（basename）を #include しているファイルを ripgrep で検索する。
// "..." と <...> の両方を対象とする。
func GetIncludedBy(absFile, root, glob string) ([]IncludeNode, error) {
	base := filepath.Base(absFile)
	if glob == "" {
		glob = strings.Join(includeReaderGlobs(), ",")
	}

	var globs []string
	for _, g := range strings.FieldsFunc(glob, func(r rune) bool { return r == ' ' || r == ',' }) {
		globs = append(globs, strings.TrimSpace(g))
	}
	// 名前を含むファイルだけを読み、順向きと同じ走査器で #include を拾う。
	// "record/record.h" のようにディレクトリ付きで書かれたものも拾う。名前の前は
	// 区切りに限る（"myrecord.h" を拾わない）。どれを指すかは呼び出し側が解決する
	byFile, err := readIncludeDirectives(context.Background(), root, globs, base)
	if errors.Is(err, errNoIncludeFiles) {
		return []IncludeNode{}, nil
	}
	if err != nil {
		return nil, err
	}

	var result []IncludeNode
	for fromAbs, ds := range byFile {
		names := false
		for _, d := range ds {
			if d.Name == base || strings.HasSuffix(d.Name, "/"+base) {
				names = true
				break
			}
		}
		if !names {
			continue
		}
		fromRel, err := filepath.Rel(root, fromAbs)
		if err != nil {
			continue
		}
		fromRel = filepath.ToSlash(fromRel)
		result = append(result, IncludeNode{ID: fromRel, Label: filepath.Base(fromRel)})
	}
	// 読んだ順は実行ごとに変わるので名前順にする
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}
