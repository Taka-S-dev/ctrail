package cli

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/render"
)

// spinnerFrames は、端末で作っている間の行の頭で回す印。
const spinnerFrames = `|/-\`

// spinnerEvery は印を回す間隔。
const spinnerEvery = 500 * time.Millisecond

// indexPrinter は索引づくりの進み具合を標準エラーに出す。端末なら 1 行を書き換え続け
// （頭の印を回し、全体の数が分かる索引は棒グラフにする）、そうでなければ（エージェントや
// パイプが読むとき）数秒おきと終わりに 1 行ずつ出す。
type indexPrinter struct {
	mu     sync.Mutex
	w      *os.File
	tty    bool
	every  time.Duration
	order  []string
	latest map[string]engine.IndexProgress
	last   time.Time
	line   termLine
	spin   int
	stop   chan struct{}
	done   chan struct{}
}

func newIndexPrinter(w *os.File) *indexPrinter {
	p := &indexPrinter{w: w, latest: map[string]engine.IndexProgress{}, every: 10 * time.Second}
	if isTerminal(w) {
		p.tty, p.every = true, 200*time.Millisecond
		p.line.w = w
		// 知らせが来ない間（ctags の段など）も印を回す
		p.stop, p.done = make(chan struct{}), make(chan struct{})
		go func() {
			defer close(p.done)
			t := time.NewTicker(spinnerEvery)
			defer t.Stop()
			for {
				select {
				case <-p.stop:
					return
				case <-t.C:
					p.mu.Lock()
					if len(p.order) > 0 {
						p.spin++
						p.draw()
					}
					p.mu.Unlock()
				}
			}
		}()
	}
	return p
}

// update は 1 つの知らせを受ける（engine.Index が 1 つずつ順に呼ぶ）。
func (p *indexPrinter) update(ev engine.IndexProgress) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.latest[ev.Index]; !ok {
		p.order = append(p.order, ev.Index)
	}
	p.latest[ev.Index] = ev
	if !ev.Final && time.Since(p.last) < p.every && !p.last.IsZero() {
		return
	}
	p.last = time.Now()
	if !p.tty {
		fmt.Fprintln(p.w, render.IndexProgress(p.snapshot()))
		return
	}
	p.draw()
}

// draw は端末の 1 行を描き直す（mu を持って呼ぶ）。
func (p *indexPrinter) draw() {
	p.line.show(string(spinnerFrames[p.spin%len(spinnerFrames)]) + " " + render.IndexProgressBar(p.snapshot()))
}

func (p *indexPrinter) snapshot() []engine.IndexProgress {
	ps := make([]engine.IndexProgress, 0, len(p.order))
	for _, k := range p.order {
		ps = append(ps, p.latest[k])
	}
	return ps
}

// close は印を止め、書き換えていた行を閉じる。
func (p *indexPrinter) close() {
	if !p.tty {
		return
	}
	close(p.stop)
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.order) > 0 {
		p.line.show("  " + render.IndexProgressBar(p.snapshot()))
	}
	p.line.end()
}

// termLine は端末の 1 行を書き換え続ける（前より短い行は空白で消す）。
type termLine struct {
	w     interface{ Write([]byte) (int, error) }
	width int
	last  string
}

func (l *termLine) show(s string) {
	if s == l.last {
		return
	}
	l.last = s
	pad := ""
	if n := len([]rune(s)); n < l.width {
		pad = strings.Repeat(" ", l.width-n)
	}
	l.width = len([]rune(s))
	fmt.Fprint(l.w, "\r"+s+pad)
}

// end は書き換えていた行を閉じ、次の出力を新しい行から始める。
func (l *termLine) end() {
	if l.width > 0 {
		fmt.Fprintln(l.w)
	}
	l.width, l.last = 0, ""
}
