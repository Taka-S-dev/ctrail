// Package engine answers the questions asked while reading C/C++ code — where
// is it defined, who calls it, what does it call, what does a change reach —
// on top of the index-backed search engine. Every answer is plain data; the
// CLI and the MCP server only format it.
package engine

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// Engine は1つのソースツリーに対する問い合わせ口。
type Engine struct {
	Root string // 絶対パス（区切りは OS のもの）

	// linkages は名前ごとの関数定義とリンケージの控え（visibility.go）。MCP として
	// 起動したままのときに索引が作り直されたら（別のプロセスが作り直しても）、
	// 索引の世代（cacheGen）の違いで捨てる。owners・funcMacros も同じ
	linkages sync.Map
	owners   sync.Map // メンバーの名前 → それを持つただ 1 つの struct（membercall.go）。"" は「無いか複数」
	// funcMacros は名前 → 関数形のマクロか（writtenBy）
	funcMacros sync.Map
	// inclClosures はファイル → 辿って取り込むヘッダーの集合（visibility.go）。ヘッダーの
	// static に届くかを確かめるのに使う。linkages と一緒に捨て、古くなったら取り直す
	inclClosures sync.Map
	// inclBuilding は閉包の鍵 → 作っている間の *sync.Mutex。並べて引く呼び出し先が同じ
	// ファイルの閉包を同時に何度も作らない
	inclBuilding sync.Map

	// excl はこのツリーの除外規則（作った時点の .ctrail/config.json）。別のルートの
	// Engine を作っても変わらない
	excl *search.ExcludeSet

	// cacheMu は控えを捨てる側（Lock）と書き足す側（RLock）を分ける。捨てた直後に、
	// 前の世代で作った答えを書き戻さないため
	cacheMu  sync.RWMutex
	cacheGen atomic.Uint64

	// defProfile は config.json の既定のビルドの設定（profile.go）。最初に使うときに読む
	profOnce   sync.Once
	defProfile *search.Profile
	profErr    error

	// retLocked は関数の名前 → ロックを持ったまま返すならそのロックの種類（locks.go）
	retLocked sync.Map

	// kconfigGap は Kconfig が読み込むと書いてあるのにツリーに無いファイル（cond.go）
	kconfigOnce sync.Once
	kconfigGap  []string
}

// derivedGen は索引から作った控え（linkages・owners・funcMacros）を今の索引の世代に
// そろえ、その世代を返す。控えを引く前に呼び、書き足すときは storeDerived に渡す。
func (e *Engine) derivedGen() uint64 {
	g := search.IndexGen(e.Root)
	if e.cacheGen.Load() == g {
		return g
	}
	e.cacheMu.Lock()
	if e.cacheGen.Load() != g {
		e.linkages.Clear()
		e.owners.Clear()
		e.funcMacros.Clear()
		e.inclClosures.Clear()
		e.cacheGen.Store(g)
	}
	e.cacheMu.Unlock()
	return g
}

// storeDerived は世代 g で作った答え v を m に控え、控えにある値を返す。作っている間に
// 世代が変わっていたら控えずに v を返す（古い索引の答えを新しい世代に残さない）。
func (e *Engine) storeDerived(m *sync.Map, g uint64, k string, v any) any {
	e.cacheMu.RLock()
	defer e.cacheMu.RUnlock()
	if e.cacheGen.Load() != g {
		return v
	}
	got, _ := m.LoadOrStore(k, v)
	return got
}

var reIdentifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// New は root を対象にした Engine を作り、そのツリーの除外設定を読み込む。
// config.json が壊れていればエラーにする（黙って除外なしで答えると、除外した
// はずのファイルが答えに混ざる）。
func New(root string) (*Engine, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return nil, errors.New("the root folder " + filepath.ToSlash(abs) + " does not exist (check --root or CTRAIL_ROOT)")
	}
	if !fi.IsDir() {
		return nil, errors.New("the root " + filepath.ToSlash(abs) + " is a file, not a folder (check --root or CTRAIL_ROOT)")
	}
	excl, err := search.LoadExcludesFromRoot(abs)
	if err != nil {
		return nil, errors.New("cannot read the settings in " + err.Error())
	}
	return &Engine{Root: abs, excl: excl}, nil
}

// IndexStale は gtags か ctags の索引のどちらかより新しいソースがあるかを返す。判定は
// ツリーの走査なので、結果を少しの間使い回す（search.IndexFreshness）。索引が無ければ false。
func (e *Engine) IndexStale() bool {
	g, c := search.IndexFreshness(e.Root)
	return g == search.FreshnessStale || c == search.FreshnessStale
}

// gtagsStale は gtags の索引より新しいソースがあるかを返す（gtags の空振りを「無い」と
// 確定してよいかの判断に使う）。
func (e *Engine) gtagsStale() bool {
	stale, _ := search.GtagsStale(e.Root)
	return stale
}

// StaleWarning は索引を使う答えに添える注意。どの索引も古くなければ空。
// ctags だけのツリー（gtags を入れていない）でも、古い tags なら注意する。
func (e *Engine) StaleWarning() string {
	g, c := search.IndexFreshness(e.Root)
	which := ""
	switch {
	case g == search.FreshnessStale && c == search.FreshnessStale:
		which = "the gtags and ctags indexes are"
	case g == search.FreshnessStale:
		which = "the gtags index is"
	case c == search.FreshnessStale:
		which = "the ctags index (tags) is"
	default:
		return ""
	}
	return "warning: " + which + " older than some sources, so code added since may be missing; update it with `ctrail index --update`"
}

// FindRoot は start から上へ辿り、索引（GTAGS / tags）か作業フォルダのある
// 最初のディレクトリを返す。どれも無ければ .git のある所、それも無ければ start。
func FindRoot(start string) string {
	dir, _ := FindRootMarker(start)
	return dir
}

// FindRootMarker は FindRoot と同じルートと、それを選んだ印（"GTAGS"、"tags"、".ctrail"、
// ".git"。どれも無ければ ""）を返す。
func FindRootMarker(start string) (string, string) {
	abs, err := filepath.Abs(start)
	if err != nil {
		return start, ""
	}
	gitRoot := ""
	for dir := abs; ; {
		for _, marker := range []string{"GTAGS", "tags", search.StateDirName} {
			if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
				return dir, marker
			}
		}
		if gitRoot == "" {
			if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
				gitRoot = dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if gitRoot != "" {
		return gitRoot, ".git"
	}
	return abs, ""
}

// Abs は利用者が渡したパスを絶対パスにする。相対パスは root からとみなす
// （作業ディレクトリからではない。出力のパスが root からの相対なので、
// そのまま渡し返せるようにする）。
func (e *Engine) Abs(p string) string {
	if p == "" {
		return ""
	}
	p = filepath.FromSlash(p)
	// AI が組み立てた Windows パスはドライブ文字が小文字のことがある
	if len(p) >= 2 && p[1] == ':' {
		p = strings.ToUpper(p[:1]) + p[1:]
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(e.Root, p)
}

// Rel は出力用に root からの相対パス（区切りは /）にする。root の外なら絶対パスのまま。
func (e *Engine) Rel(p string) string {
	if p == "" {
		return ""
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(e.Root, abs)
	}
	rel, err := filepath.Rel(e.Root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

// Dir は dir 引数を検索範囲に直す。空なら root。無ければ理由を返す。
func (e *Engine) Dir(dir string) (string, error) {
	if dir == "" {
		return e.Root, nil
	}
	abs := e.Abs(dir)
	fi, err := os.Stat(abs)
	if err != nil {
		return abs, errors.New("no such directory under the root: " + dir + " (root is " + filepath.ToSlash(e.Root) + ")")
	}
	if !fi.IsDir() {
		return abs, errors.New(dir + " is a file, not a directory")
	}
	return abs, nil
}

func isCLike(path string) bool { return search.KindOf(path) != search.KindOther }

// Loc は出力に使う位置。
type Loc struct {
	File string `json:"file"`
	Line int    `json:"line"`
}
