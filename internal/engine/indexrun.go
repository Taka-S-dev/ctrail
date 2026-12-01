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
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/proc"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// IndexProgress は索引づくりの進み具合の知らせ。Done は読んだファイルの数、Total はその
// 全体の数（gtags の作り直しは見積もりで、分からなければ 0）。Phase は今していること。
type IndexProgress struct {
	Index   string        `json:"index"`
	Phase   string        `json:"phase"`
	Done    int           `json:"done,omitempty"`
	Total   int           `json:"total,omitempty"`
	Approx  bool          `json:"approx,omitempty"` // Total が見積もり
	Elapsed time.Duration `json:"-"`
	Final   bool          `json:"final,omitempty"` // この索引の最後の知らせ
}

// indexHeartbeat は、進みが無くても経過時間を知らせる間隔。
var indexHeartbeat = 2 * time.Second

// Index は gtags / ctags の索引を作る（または更新する）。2 つは同時に作る。progress は
// 進み具合の知らせで、1 つずつ順に呼ばれる。作り直しは新しい索引を作業フォルダで作って
// から差し替えるので、作っている間も古い索引で答えられ、途中で止めても古い索引が残る。
func (e *Engine) Index(ctx context.Context, opt IndexOptions, progress func(IndexProgress)) IndexResult {
	var mu sync.Mutex
	state := newIndexStateWriter(e.Root)
	report := func(p IndexProgress) {
		state.update(p)
		if progress == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		progress(p)
	}
	var steps [2]*IndexStep
	var wg sync.WaitGroup
	if opt.Gtags {
		wg.Add(1)
		go func() {
			defer wg.Done()
			steps[0] = e.indexGtags(ctx, opt.Update, report)
		}()
	}
	if opt.Ctags {
		wg.Add(1)
		go func() {
			defer wg.Done()
			steps[1] = e.indexCtags(ctx, report)
		}()
	}
	wg.Wait()
	var res IndexResult
	for _, st := range steps {
		if st != nil {
			res.Steps = append(res.Steps, *st)
		}
	}
	state.finish(res)
	return res
}

// indexTicker は、進みが変わったときと一定の間隔ごとに、経過時間を付けて知らせる。
type indexTicker struct {
	mu     sync.Mutex
	cur    IndexProgress
	t0     time.Time
	report func(IndexProgress)
	stop   chan struct{}
	done   chan struct{}
}

func startTicker(index, phase string, report func(IndexProgress)) *indexTicker {
	t := &indexTicker{cur: IndexProgress{Index: index, Phase: phase}, t0: time.Now(), report: report,
		stop: make(chan struct{}), done: make(chan struct{})}
	t.send()
	go func() {
		defer close(t.done)
		tk := time.NewTicker(indexHeartbeat)
		defer tk.Stop()
		for {
			select {
			case <-t.stop:
				return
			case <-tk.C:
				t.send()
			}
		}
	}()
	return t
}

func (t *indexTicker) send() {
	t.mu.Lock()
	p := t.cur
	t.mu.Unlock()
	p.Elapsed = time.Since(t.t0)
	t.report(p)
}

func (t *indexTicker) update(f func(p *IndexProgress)) {
	t.mu.Lock()
	f(&t.cur)
	t.mu.Unlock()
}

// finish は間隔の知らせを止め、最後の知らせを送る。
func (t *indexTicker) finish(err error) {
	close(t.stop)
	<-t.done
	t.update(func(p *IndexProgress) {
		p.Phase, p.Final = "done", true
		if err != nil {
			p.Phase = "failed"
		}
	})
	t.send()
}

func (e *Engine) indexGtags(ctx context.Context, update bool, report func(IndexProgress)) *IndexStep {
	t0 := time.Now()
	step := &IndexStep{Index: "gtags"}
	var err error
	switch {
	case !search.GtagsInPath():
		err = errors.New("gtags is not installed")
	case update && search.GtagsIndexed(e.Root):
		tk := startTicker("gtags", "updating", report)
		err = search.GtagsUpdateIndexProgress(ctx, e.Root, func(done, total int) {
			tk.update(func(p *IndexProgress) { p.Done, p.Total, p.Approx = done, total, false })
		})
		tk.finish(err)
	default:
		tk := startTicker("gtags", "building", report)
		// 全体の数は gtags が出さないので、並べて数えて見積もる
		cctx, cancel := context.WithCancel(ctx)
		go func() {
			if n, ok := search.CountGtagsSources(cctx, e.Root); ok && n > 0 {
				tk.update(func(p *IndexProgress) {
					if n > p.Done {
						p.Total, p.Approx = n, true
					}
				})
			}
		}()
		err = search.GtagsBuildIndexProgress(ctx, e.Root, func(done, _ int) {
			tk.update(func(p *IndexProgress) {
				p.Done = done
				if p.Total > 0 && done > p.Total {
					p.Total = done // 見積もりより多かった
				}
			})
		})
		cancel()
		tk.finish(err)
	}
	step.OK = err == nil
	if err != nil {
		step.Message = err.Error()
	}
	search.GtagsResetStale(e.Root)
	step.Seconds = int(time.Since(t0).Seconds())
	return step
}

func (e *Engine) indexCtags(ctx context.Context, report func(IndexProgress)) *IndexStep {
	t0 := time.Now()
	step := &IndexStep{Index: "ctags"}
	bin, universal, ok := findCtagsBin()
	if !ok {
		step.Message = "ctags is not installed"
		return step
	}
	tk := startTicker("ctags", "building", report)
	msg, err := runCtags(ctx, e.Root, bin, universal)
	step.OK = err == nil
	step.Message = msg
	if err != nil {
		step.Message = err.Error()
	}
	if step.OK && !universal {
		step.Message = strings.TrimSpace(step.Message + " (not Universal Ctags: kinds and line numbers are less reliable)")
	}
	// tags が書き換わったので、索引から作った控えを捨てさせる
	search.BumpIndexGen(e.Root)
	if step.OK {
		// マクロ名の表（とそのサイドカー）を今作っておく。後の問い合わせが
		// GB 級の tags を読み直さずに済む
		tk.update(func(p *IndexProgress) { p.Phase = "reading macro names" })
		search.CtagsMacroWait(e.Root, 5*time.Minute)
	}
	tk.finish(err)
	step.Seconds = int(time.Since(t0).Seconds())
	return step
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
//
// 作業フォルダで作ってから差し替える。作っている間も古い tags で答えられ、途中で
// 止まっても古い tags が壊れずに残る。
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
	if err := search.EnsureStateDir(root); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(search.StateDir(root), "ctags-build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	staged := filepath.Join(stage, "tags")
	args = append(args, "-f", staged, ".")
	cmd := proc.CommandContext(ctx, bin, args...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	written := func() bool {
		fi, serr := os.Stat(staged)
		return serr == nil && fi.Mode().IsRegular()
	}
	msg := ""
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		// exit 1 は、警告だけで tags は作られたときと、本当の失敗（知らない指定、書けない
		// tags）のときがある。tags が書かれたかで分ける
		if !written() {
			return "", fmt.Errorf("ctags did not write the tags file: %s", firstLines(stderr.String(), 3))
		}
		msg, err = "warnings: "+firstLines(stderr.String(), 3), nil
	}
	if err != nil {
		if s := stderr.String(); s != "" {
			return "", fmt.Errorf("%w: %s", err, firstLines(s, 3))
		}
		return "", err
	}
	if !written() {
		return "", fmt.Errorf("ctags did not write the tags file: %s", firstLines(stderr.String(), 3))
	}
	if err := search.ReplaceIndexFiles(ctx, stage, root, []string{"tags"}); err != nil {
		return "", err
	}
	return msg, nil
}
