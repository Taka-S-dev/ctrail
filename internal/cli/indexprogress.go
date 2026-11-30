package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/render"
)

// indexPrinter は索引づくりの進み具合を標準エラーに出す。端末なら 1 行を書き換え続け、
// そうでなければ（エージェントやパイプが読むとき）数秒おきと終わりに 1 行ずつ出す。
type indexPrinter struct {
	w      *os.File
	tty    bool
	every  time.Duration
	order  []string
	latest map[string]engine.IndexProgress
	last   time.Time
	width  int
}

func newIndexPrinter(w *os.File) *indexPrinter {
	p := &indexPrinter{w: w, latest: map[string]engine.IndexProgress{}, every: 10 * time.Second}
	if fi, err := w.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		p.tty, p.every = true, 200*time.Millisecond
	}
	return p
}

// update は 1 つの知らせを受ける（engine.Index が 1 つずつ順に呼ぶ）。
func (p *indexPrinter) update(ev engine.IndexProgress) {
	if _, ok := p.latest[ev.Index]; !ok {
		p.order = append(p.order, ev.Index)
	}
	p.latest[ev.Index] = ev
	if !ev.Final && time.Since(p.last) < p.every && !p.last.IsZero() {
		return
	}
	p.last = time.Now()
	line := render.IndexProgress(p.snapshot())
	if !p.tty {
		fmt.Fprintln(p.w, line)
		return
	}
	pad := ""
	if n := len(line); n < p.width {
		pad = strings.Repeat(" ", p.width-n)
	}
	p.width = len(line)
	fmt.Fprint(p.w, "\r"+line+pad)
}

func (p *indexPrinter) snapshot() []engine.IndexProgress {
	ps := make([]engine.IndexProgress, 0, len(p.order))
	for _, k := range p.order {
		ps = append(ps, p.latest[k])
	}
	return ps
}

// close は書き換えていた行を閉じる。
func (p *indexPrinter) close() {
	if p.tty && p.width > 0 {
		fmt.Fprintln(p.w)
	}
}
