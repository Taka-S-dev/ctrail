package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// 除外はユーザーが宣言したものだけを使う。既定は空。
//
// 生成物らしいパスを推測して既定で落とすと、結果が理由なく消える。この道具は
// 他の場所ではそうしていない（遷移元が読めなければ `?`、ディレクトリが無ければ
// 理由、索引が古ければ警告）。何を対象にするかはツリーごとの事情で、外から
// 当てられるものではない。
//
// 構文は .gitignore に合わせる。書き方を覚え直させないためと、rg 自身が
// gitignore の実装を持っているため。検索は rg に `--ignore-file` で丸ごと
// 任せ、索引（gtags / ctags）が返したヒットだけをこちらの照合器で落とす。
// 二重実装になるので、両者が一致することは rg を正解とした差分テストで見る。
//
// 規則はルートごとの組（ExcludeSet）で持ち、作った後は変えない。プロセスで 1 組に
// すると、別のルートで Engine を作っただけで、先に作った Engine の除外が消える。
// パスを受け取る問い合わせ（IsExcluded、rg の起動）は、そのパスを含むルートの組を
// 使う（入れ子なら深い方）。どのルートにも入らないパスには、最後に設定した組を
// 当てる。ルートを 1 つだけ使う CLI や MCP ではこれまでと同じ動きになる。設定の
// 読み直しは組の差し替えで、走っている rg は渡された古い組のまま走り切る。
var (
	excludeMu   sync.RWMutex
	excludeSets = map[string]*ExcludeSet{} // FileKey(root) → 組
	excludeCur  = &ExcludeSet{}            // 最後に設定した組
	excludeSeq  int
)

// ExcludeSet は 1 つのルートの除外規則。作った後は変えない。
type ExcludeSet struct {
	root  string
	key   string // FileKey(root)。照合のたびに作らない
	pats  []string
	rules []excludeRule
	file  string // rg に渡すパターンファイル（規則が無いか、否定を含むときは空）
}

// Patterns は除外パターンを返す（nil の組は除外なし）。
func (x *ExcludeSet) Patterns() []string {
	if x == nil {
		return nil
	}
	return append([]string(nil), x.pats...)
}

// excludesFor は p（ファイルかディレクトリ）に当てる組を返す。
func excludesFor(p string) *ExcludeSet {
	excludeMu.RLock()
	defer excludeMu.RUnlock()
	if p != "" && len(excludeSets) > 0 {
		fk := FileKey(p)
		var best *ExcludeSet
		for _, x := range excludeSets {
			if (fk == x.key || strings.HasPrefix(fk, strings.TrimSuffix(x.key, "/")+"/")) && (best == nil || len(x.key) > len(best.key)) {
				best = x
			}
		}
		if best != nil {
			return best
		}
	}
	return excludeCur
}

// anyExcludes はどこかの組に規則があるか（無ければ照合を省ける）。
func anyExcludes() bool {
	excludeMu.RLock()
	defer excludeMu.RUnlock()
	if len(excludeCur.rules) > 0 {
		return true
	}
	for _, x := range excludeSets {
		if len(x.rules) > 0 {
			return true
		}
	}
	return false
}

// excludeRule は1行のパターン。
type excludeRule struct {
	neg      bool // `!` 先頭。直前までの判定を打ち消す
	dirOnly  bool // `/` 終わり。ディレクトリにだけ当たる
	anchored bool // ルート起点に固定（先頭 `/` か、区切りを含む）
	segs     []string
}

// SetExcludes は root の除外パターンを差し替え、その組を返す。root は相対パスを
// 組み立てる基準で、パターンはこの root からの相対パスに照合される。別の root の
// 組には触れない。
func SetExcludes(root string, pats []string) *ExcludeSet {
	clean := make([]string, 0, len(pats))
	for _, p := range pats {
		if p = strings.TrimRight(strings.TrimLeft(p, " \t"), " \t"); p != "" {
			clean = append(clean, filepath.ToSlash(p))
		}
	}
	rules := make([]excludeRule, 0, len(clean))
	for _, p := range clean {
		if r, ok := parseExcludeRule(p); ok {
			rules = append(rules, r)
		}
	}

	// 否定 (`!`) を含む宣言は rg へ前倒ししない。rg が区切りを含むパターンを
	// 絶対パスの検索対象へ適用するかはバージョンで異なり（実測: Windows の
	// rg 15.1 は適用、CI の Ubuntu の rg は不適用）、否定だけが不発になると
	// 「戻したはずのファイル」を rg が先に落とす。前倒しが落としてよいのは
	// IsExcluded の部分集合だけで、否定なしならどのパターンが不発でも
	// 「落とし足りない」側にしか倒れない。
	hasNeg := false
	for _, r := range rules {
		if r.neg {
			hasNeg = true
			break
		}
	}
	x := &ExcludeSet{root: root, key: FileKey(root), pats: clean, rules: rules}
	excludeMu.Lock()
	if !hasNeg {
		x.file = writeExcludeFile(clean, &excludeSeq)
	}
	old := excludeSets[x.key]
	if root != "" {
		excludeSets[x.key] = x
	}
	if old == nil && excludeCur.root == root {
		old = excludeCur
	}
	excludeCur = x
	excludeMu.Unlock()

	// ctags のシンボル表は除外済みで作られるので、規則が変わったら捨てる
	// （次の要求でサイドカーの指紋不一致から作り直される）
	CtagsMacroTrim()

	// 実行中の rg が掴んでいると Windows では消せない。放置しても一時ディレクトリ
	// ごと消えるので、失敗は無視してよい
	if old != nil && old.file != "" && old.file != x.file {
		_ = os.Remove(old.file)
	}
	return x
}

// LoadExcludesFromRoot は root の .ctrail/config.json から除外規則を読んで適用し、
// その組を返す。ファイルが無ければ除外なし。読めない・JSON として壊れているときは
// エラーを返す（黙って除外なしにすると、除外したはずのものが答えに混ざる）。その
// ときも組は除外なしで差し替える。
func LoadExcludesFromRoot(root string) (*ExcludeSet, error) {
	var cfg struct {
		Exclude []string `json:"exclude"`
	}
	path := stateFile(root, "config.json")
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if jerr := json.Unmarshal(data, &cfg); jerr != nil {
			return SetExcludes(root, nil), fmt.Errorf("%s: %s", filepath.ToSlash(path), JSONError(data, jerr))
		}
	case !errors.Is(err, fs.ErrNotExist):
		return SetExcludes(root, nil), err
	}
	return SetExcludes(root, cfg.Exclude), nil
}

// ExcludesFor は root に当てる除外パターンを返す。
func ExcludesFor(root string) []string { return excludesFor(root).Patterns() }

// RgIgnoreArgs は rg に渡す除外指定を返す（除外が無ければ空）。
//
// glob (`--glob !p`) ではなくパターンファイルを使うのは、区切りを含む glob が
// 検索ルートではなくカレントディレクトリ基準で照合されるため。MCP サーバーのように
// カレントがルートと限らないプロセスでは当てにできず、`ssl/html` が効かなかった。`--ignore-file` は
// gitignore の意味論で解釈される（否定を rg に渡さない理由は SetExcludes 参照）。
//
// rg への前倒し自体は省けない。Go 側だけで落とす形は、除外対象を読んでから
// 捨てるぶん 5 倍遅かった（openssl の ssl3_read_bytes 検索で 130ms → 674ms）。
//
// 使うときは RgWorkDir(dir) を cmd.Dir に入れること。パターンの基準が cwd なので、
// これを忘れると区切りを含むパターンが黙って効かなくなる。
func RgIgnoreArgs(dir string) []string {
	x := excludesFor(dir)
	if x.file == "" {
		return nil
	}
	return []string{"--ignore-file", x.file}
}

// RgWorkDir は dir を検索する rg を起動すべきディレクトリ（除外パターンの基準）を返す。
func RgWorkDir(dir string) string {
	x := excludesFor(dir)
	if x.file == "" {
		return ""
	}
	return x.root
}

// excludeScope は検索に当てる除外の組を選ぶためのパス（検索するディレクトリ、
// 無ければ最初のファイル）。
func (o Options) excludeScope() string {
	if o.Dir != "" {
		return o.Dir
	}
	if len(o.Files) > 0 {
		return o.Files[0]
	}
	return ""
}

// IsExcluded はファイルが除外対象かを返す。
func IsExcluded(file string) bool { return isExcluded(file, false) }

// IsExcludedDir はディレクトリが除外対象かを返す。
// `doc/` のようにディレクトリだけを指すパターンがあるので、ファイルとは分ける。
func IsExcludedDir(dir string) bool { return isExcluded(dir, true) }

func isExcluded(p string, isDir bool) bool {
	x := excludesFor(p)
	root, rules := x.root, x.rules
	if len(rules) == 0 {
		return false
	}
	rel := filepath.ToSlash(p)
	if root != "" {
		if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
	}
	segs := strings.Split(strings.Trim(rel, "/"), "/")

	// 親から順に見る。途中のディレクトリが除外されたらその配下は全部除外で、
	// 後ろの否定でも戻せない（gitignore と同じ）
	for i := 1; i <= len(segs); i++ {
		last := i == len(segs)
		if excludedAt(rules, segs[:i], !last || isDir) {
			return true
		}
	}
	return false
}

// excludedAt は1つのパス（segs）が除外されるかを、最後に当たった行で決める。
func excludedAt(rules []excludeRule, segs []string, isDir bool) bool {
	excluded := false
	for _, r := range rules {
		if r.dirOnly && !isDir {
			continue
		}
		if !matchRule(r, segs) {
			continue
		}
		excluded = !r.neg
	}
	return excluded
}

func matchRule(r excludeRule, segs []string) bool {
	if r.anchored {
		return matchSegs(r.segs, segs)
	}
	// 区切りを含まないパターンはどの階層にも当たる。呼び出し側が親から順に
	// 全ての階層を渡してくるので、ここでは末尾だけを見ればよい
	ok, _ := path.Match(r.segs[0], segs[len(segs)-1])
	return ok
}

func matchSegs(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		// 末尾の `**` は「中身」を指す。`foo/**` は foo 自身には当たらない
		if len(pat) == 1 {
			return len(segs) > 0
		}
		for i := 0; i <= len(segs); i++ {
			if matchSegs(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	if ok, _ := path.Match(pat[0], segs[0]); !ok {
		return false
	}
	return matchSegs(pat[1:], segs[1:])
}

// parseExcludeRule は1行を解釈する（コメント・空行は ok=false）。
func parseExcludeRule(line string) (excludeRule, bool) {
	var r excludeRule
	if strings.HasPrefix(line, "#") {
		return r, false // コメント。`#` 自体を指したいなら `\#`
	}
	if strings.HasPrefix(line, "!") {
		r.neg = true
		line = line[1:]
	} else if strings.HasPrefix(line, `\`) {
		// `\!` `\#` は先頭記号のエスケープ
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		r.dirOnly = true
		line = strings.TrimSuffix(line, "/")
	}
	if strings.HasPrefix(line, "/") {
		r.anchored = true
		line = strings.TrimPrefix(line, "/")
	}
	if line == "" {
		return r, false
	}
	r.segs = strings.Split(line, "/")
	if len(r.segs) > 1 {
		r.anchored = true // 区切りを含む = ルート起点（gitignore と同じ）
	}
	return r, true
}

var excludeTmpDir struct {
	once sync.Once
	path string
}

// writeExcludeFile は rg に渡すパターンファイルを書く（空なら書かない）。
// 名前を毎回変えるのは、実行中の rg が古い内容を読まないようにするため。
func writeExcludeFile(pats []string, seq *int) string {
	if len(pats) == 0 {
		return ""
	}
	excludeTmpDir.once.Do(func() {
		if d, err := os.MkdirTemp("", "ctrail-exclude"); err == nil {
			excludeTmpDir.path = d
		}
	})
	dir := excludeTmpDir.path
	if dir == "" {
		return ""
	}
	*seq++
	p := filepath.Join(dir, "exclude"+strconv.Itoa(*seq)+".ignore")
	if err := os.WriteFile(p, []byte(strings.Join(pats, "\n")+"\n"), 0644); err != nil {
		return ""
	}
	return p
}

// dropExcludedHits は索引が返したヒットから除外対象を落とす。
// 索引のキャッシュは生のまま持ち、出す直前に落とす。キャッシュ側で落とすと
// 設定を変えてもキャッシュが切れるまで反映されない。
func dropExcludedHits(hits []DefHit) []DefHit {
	if !anyExcludes() {
		return hits
	}
	out := hits[:0:0]
	for _, h := range hits {
		if !IsExcluded(h.File) {
			out = append(out, h)
		}
	}
	return out
}
