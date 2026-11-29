package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/proc"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// Status は索引と道具の状態。位置を答える前に「その位置を信じてよいか」を決める材料。
type Status struct {
	Root    string        `json:"root"`
	Gtags   GtagsStatus   `json:"gtags"`
	Ctags   CtagsStatus   `json:"ctags"`
	Rg      bool          `json:"rg"`
	RefMap  RefMapState   `json:"refmap"`
	Exclude []string      `json:"exclude,omitempty"`
	Hints   []string      `json:"hints,omitempty"`
	Elapsed time.Duration `json:"-"`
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
	Built     bool `json:"built"`
	Stale     bool `json:"stale"`
	EstimateS int  `json:"estimate_seconds,omitempty"`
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
	s.RefMap = RefMapState{Built: rm.Built, Stale: rm.Stale, EstimateS: rm.EstimateS}
	s.Exclude = e.excl.Patterns()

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
		s.Hints = append(s.Hints, fmt.Sprintf("The structure map is not built (about %ds). Run `ctrail structure --build` when you need it.", s.RefMap.EstimateS))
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
}

type IndexStep struct {
	Index   string `json:"index"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Seconds int    `json:"seconds"`
}

// Index は gtags / ctags の索引を作る（または更新する）。progress は進み具合の1行ずつ。
func (e *Engine) Index(ctx context.Context, opt IndexOptions, progress func(string)) IndexResult {
	if progress == nil {
		progress = func(string) {}
	}
	var res IndexResult
	if opt.Gtags {
		t0 := time.Now()
		step := IndexStep{Index: "gtags"}
		var err error
		switch {
		case !search.GtagsInPath():
			err = errors.New("gtags is not installed")
		case opt.Update && search.GtagsIndexed(e.Root):
			progress("gtags: updating " + filepath.ToSlash(e.Root))
			err = search.GtagsUpdateIndex(ctx, e.Root)
		default:
			progress("gtags: building " + filepath.ToSlash(e.Root))
			err = search.GtagsBuildIndex(ctx, e.Root)
		}
		step.OK = err == nil
		if err != nil {
			step.Message = err.Error()
		}
		search.GtagsResetStale(e.Root)
		step.Seconds = int(time.Since(t0).Seconds())
		res.Steps = append(res.Steps, step)
	}
	if opt.Ctags {
		t0 := time.Now()
		step := IndexStep{Index: "ctags"}
		bin, universal, ok := findCtagsBin()
		if !ok {
			step.Message = "ctags is not installed"
		} else {
			progress("ctags: building " + filepath.ToSlash(e.Root) + " with " + filepath.ToSlash(bin))
			msg, err := runCtags(ctx, e.Root, bin, universal)
			step.OK = err == nil
			step.Message = msg
			if err != nil {
				step.Message = err.Error()
			}
			if step.OK && !universal {
				step.Message = strings.TrimSpace(step.Message + " (not Universal Ctags: kinds and line numbers are less reliable)")
			}
			if step.OK {
				// マクロ名の表（とそのサイドカー）を今作っておく。後の問い合わせが
				// GB 級の tags を読み直さずに済む
				progress("ctags: reading macro names")
				search.CtagsMacroWait(e.Root, 5*time.Minute)
			}
		}
		// tags が書き換わったので、索引から作った控えを捨てさせる（失敗しても途中まで
		// 書き換わっているかもしれない）
		search.BumpIndexGen(e.Root)
		step.Seconds = int(time.Since(t0).Seconds())
		res.Steps = append(res.Steps, step)
	}
	return res
}

// runCtags は root に tags を作る。
//
// root をカレントにして "." を渡し、相対パスで記録させる（tags の場所基準で
// 解決するのがエディタ共通の規約で、ツリーを移動しても壊れない）。Universal
// Ctags の既定 (u-ctags) は Windows でもパス区切りが / になり、エディタによっては
// 解決できないため、e-ctags 形式を明示する。Exuberant はこのオプションを知らないが、
// 既定の出力が元々 e-ctags 形式なので付けない。
//
// 索引を C/C++ に絞る。全言語のままだとツリーに紛れた生成物（minified JS 等）まで
// 拾う（手元で試したある版の openssl では 490MB / 34 秒ほどかかり、C/C++ だけなら
// 10MB / 2.9 秒ほどで済んだ）。
// 空白始まりのタグ名がソート済みヘッダを押し下げて二分探索を壊すのも防げる。
func runCtags(ctx context.Context, root, bin string, universal bool) (string, error) {
	// 隠しフォルダ（.git、エディタの履歴の .history など）は外す。gtags は元から入れないので、
	// 入れると ctags にだけ古い写しの定義が残り、同じ名前の定義が増えて見える。
	// `.*` のような形は起点の "." にも合って全部が外れるので、名前で並べる
	args := []string{"-R", "--fields=+n", "--languages=C,C++"}
	for _, d := range []string{".git", ".svn", ".hg", ".history", ".vscode", ".idea", ".cache", ".ctrail", ".vs"} {
		args = append(args, "--exclude="+d)
	}
	if universal {
		args = append(args, "--output-format=e-ctags")
	}
	args = append(args, "-f", filepath.Join(root, "tags"), ".")
	cmd := proc.CommandContext(ctx, bin, args...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	start := time.Now().Add(-2 * time.Second) // ファイルの時刻の粒度の分だけ前から
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		// exit 1 は、警告だけで tags は作られたときと、本当の失敗（知らない指定、書けない
		// tags、「tags ではないので上書きしない」）のときがある。tags が書き直されたかで分ける
		if fi, serr := os.Stat(filepath.Join(root, "tags")); serr == nil && fi.Mode().IsRegular() && fi.Size() > 0 && fi.ModTime().After(start) {
			return "warnings: " + firstLines(stderr.String(), 3), nil
		}
		return "", fmt.Errorf("ctags did not write the tags file: %s", firstLines(stderr.String(), 3))
	}
	if err != nil {
		if s := stderr.String(); s != "" {
			return "", fmt.Errorf("%w: %s", err, firstLines(s, 3))
		}
		return "", err
	}
	return "", nil
}

func firstLines(s string, n int) string {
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
