package engine

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/proc"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// Status は索引と道具の状態。位置を答える前に「その位置を信じてよいか」を決める材料。
type Status struct {
	Root   string      `json:"root"`
	Gtags  GtagsStatus `json:"gtags"`
	Ctags  CtagsStatus `json:"ctags"`
	Rg     bool        `json:"rg"`
	RefMap RefMapState `json:"refmap"`
	// Include は #include <...> の探し方（-I の順）と、その出どころ
	Include search.IncludeOrder `json:"include"`
	Exclude []string            `json:"exclude,omitempty"`
	// Config は .ctrail/config.json の問題（知らない鍵、型の違う値）。その設定は効いていない
	Config []string `json:"config_problems,omitempty"`
	// Changed は索引の後に変わったソース（どちらかの索引が古いときだけ数える）
	Changed *ChangedSources `json:"changed,omitempty"`
	// Coverage は status --coverage のときの、索引に入らないファイルの数え上げ
	Coverage *Coverage     `json:"coverage,omitempty"`
	Hints    []string      `json:"hints,omitempty"`
	Elapsed  time.Duration `json:"-"`
}

// Freshness は "fresh" / "stale" / "unknown"（確かめられなかった）。索引が無ければ空。
// Stale は Freshness が "stale" のときだけ true（unknown を fresh と区別するには Freshness を見る）。
type GtagsStatus struct {
	Installed bool   `json:"installed"`
	Indexed   bool   `json:"indexed"`
	Stale     bool   `json:"stale"`
	Freshness string `json:"freshness,omitempty"`
	BuiltAgo  string `json:"built_ago,omitempty"`
}

type CtagsStatus struct {
	Bin       string `json:"bin,omitempty"`
	Universal bool   `json:"universal"`
	Indexed   bool   `json:"indexed"`
	Stale     bool   `json:"stale"`
	Freshness string `json:"freshness,omitempty"`
	BuiltAgo  string `json:"built_ago,omitempty"`
}

type RefMapState struct {
	Built   bool  `json:"built"`
	Stale   bool  `json:"stale"`
	IndexMB int64 `json:"index_mb,omitempty"`
}

// Status は索引の有無・鮮度と、足りないときに何をすればよいかを返す。
// 鮮度の判定はツリーを走査するので、ここでだけ行う。
func (e *Engine) Status() Status {
	t0 := time.Now()
	s := Status{Root: filepath.ToSlash(e.Root)}
	s.Gtags.Installed = search.GtagsInPath()
	s.Gtags.Indexed = search.GtagsIndexed(e.Root)
	// 両方の索引の鮮度を 1 回の走査で確かめる
	gf, cf := search.IndexFreshnessNow(e.Root)
	if s.Gtags.Indexed {
		s.Gtags.Freshness = string(gf)
		s.Gtags.Stale = gf == search.FreshnessStale
		s.Gtags.BuiltAgo = ago(search.IndexBuiltAt(e.Root, "GTAGS"))
	}
	bin, universal, ok := findCtagsBin()
	if ok {
		s.Ctags.Bin = filepath.ToSlash(bin)
		s.Ctags.Universal = universal
	}
	s.Ctags.Indexed = search.CtagsIndexed(e.Root)
	if s.Ctags.Indexed {
		s.Ctags.Freshness = string(cf)
		s.Ctags.Stale = cf == search.FreshnessStale
		s.Ctags.BuiltAgo = ago(search.IndexBuiltAt(e.Root, "tags"))
	}
	_, err := exec.LookPath("rg")
	s.Rg = err == nil
	rm := search.RefMapStat(e.Root)
	s.RefMap = RefMapState{Built: rm.Built, Stale: rm.Stale, IndexMB: rm.IndexMB}
	s.Include = search.IncludeOrderFor(e.Root)
	s.Exclude = e.excl.Patterns()
	s.Config = search.CheckConfig(e.Root)
	if s.Gtags.Stale || s.Ctags.Stale {
		s.Changed = e.changedSources()
	}

	switch {
	case !s.Rg:
		s.Hints = append(s.Hints, "ripgrep (rg) is not on PATH; text search and the fallbacks need it.")
	}
	switch {
	case !s.Gtags.Installed:
		s.Hints = append(s.Hints, "GNU Global (gtags/global) is not installed; callers, references and the structure map are much better with it.")
	case !s.Gtags.Indexed:
		s.Hints = append(s.Hints, "No gtags index. Run `ctrail index` to build it.")
	case s.Gtags.Stale:
		s.Hints = append(s.Hints, "The gtags index is older than some sources, so line numbers may be off. Run `ctrail index --update`.")
	}
	switch {
	case !ok:
		s.Hints = append(s.Hints, "ctags is not installed; symbol name search needs Universal Ctags.")
	case !s.Ctags.Indexed:
		s.Hints = append(s.Hints, "No ctags index (tags). Run `ctrail index` to build it; symbol name search needs it.")
	case !universal:
		s.Hints = append(s.Hints, "The ctags found is not Universal Ctags ("+s.Ctags.Bin+"); kinds and line numbers are less reliable.")
	}
	if s.Ctags.Stale {
		s.Hints = append(s.Hints, "The ctags index (tags) is older than some sources, so symbols added since are missing. Run `ctrail index --update`.")
	}
	if s.Gtags.Indexed && !s.RefMap.Built {
		s.Hints = append(s.Hints, fmt.Sprintf("The structure map is not built. Run `ctrail structure --build` when you need it; it reads the whole gtags index (%d MB), which can take from seconds to minutes.", s.RefMap.IndexMB))
	}
	s.Elapsed = time.Since(t0)
	return s
}

func ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// IndexOptions は索引を作る範囲。
type IndexOptions struct {
	Gtags  bool
	Ctags  bool
	Update bool // gtags を差分更新する（索引が無ければ作る）
}

// IndexResult は作った索引ごとの結果。
type IndexResult struct {
	Steps []IndexStep `json:"steps"`
	// Files は索引に入る C/C++ のファイルの数（0 なら違うフォルダを索引にしたかもしれない）
	Files *IndexFiles `json:"files,omitempty"`
}

// IndexFiles はルートの下の C/C++ のファイルの数（除外したフォルダは数えない）。
type IndexFiles struct {
	Sources int `json:"sources"`
	Headers int `json:"headers"`
}

// CountSourceFiles はルートの下の C/C++ のソースとヘッダーを数える（索引の鮮度を見るときと
// 同じ規則で歩く）。
func (e *Engine) CountSourceFiles() IndexFiles {
	var n IndexFiles
	search.WalkTreeFiles(e.Root, func(path string, _ fs.DirEntry) bool {
		switch search.KindOf(path) {
		case search.KindUnit:
			n.Sources++
		case search.KindHeader, search.KindFragment:
			n.Headers++
		}
		return true
	})
	return n
}

type IndexStep struct {
	Index   string `json:"index"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Seconds int    `json:"seconds"`
}

func firstLines(s string, n int) string {
	// 道具の stderr は Windows ではコンソールの符号（日本語なら Shift-JIS）のことがある
	if !utf8.ValidString(s) {
		s = search.DecodeText([]byte(s))
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "...")
	}
	return strings.Join(lines, " / ")
}

// findCtagsBin は Universal Ctags を優先して ctags の場所を返す。
// 第2戻り値は Universal Ctags かどうか（対応オプションが違う）。
func findCtagsBin() (string, bool, bool) {
	var candidates []string
	if p := os.Getenv("CTRAIL_CTAGS"); p != "" {
		candidates = append(candidates, p)
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			filepath.Join(home, "scoop", "shims", "ctags.exe"),
			filepath.Join(home, "scoop", "shims", "ctags"),
		)
	}
	if p, err := exec.LookPath("ctags"); err == nil {
		candidates = append(candidates, p)
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		out, err := proc.Command(p, "--version").Output()
		if err != nil {
			continue
		}
		if strings.Contains(string(out), "Universal Ctags") {
			return p, true, true
		}
	}
	if p, err := exec.LookPath("ctags"); err == nil {
		return p, false, true
	}
	return "", false, false
}
