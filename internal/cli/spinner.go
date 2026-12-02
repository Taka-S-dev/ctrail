package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// spinner.go は、人が端末で打った問いが長くかかるとき、標準エラーの 1 行で生きていることを
// 見せる（印を回し、かかった時間を出す）。答えを出す前に行を消す。端末でないとき
// （パイプ、エージェント、MCP サーバー）は何も出さない。

// spinnerAfter は行を出し始めるまでの時間。速い問いには何も出さない。
var spinnerAfter = time.Second

// noSpinner は自分で進み具合を出すか、入力を待つコマンド。
var noSpinner = map[string]bool{
	"index": true, "status": true, "mcp": true, "version": true, "stack": true, "structure": true,
}

type spinner struct {
	mu      sync.Mutex
	w       io.Writer
	what    string
	start   time.Time
	width   int
	spin    int
	stopped bool
	stop    chan struct{}
	done    chan struct{}
}

// startSpinner は what（"callers palloc"）の行を spinnerAfter の後から回し始める。
func startSpinner(w io.Writer, what string) *spinner {
	s := &spinner{w: w, what: what, start: time.Now(), stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		select {
		case <-s.stop:
			return
		case <-time.After(spinnerAfter):
		}
		t := time.NewTicker(spinnerEvery / 2)
		defer t.Stop()
		for {
			s.draw()
			select {
			case <-s.stop:
				return
			case <-t.C:
			}
		}
	}()
	return s
}

func (s *spinner) draw() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	line := fmt.Sprintf("%c %s ... %.0fs (Ctrl-C stops it)", spinnerFrames[s.spin%len(spinnerFrames)], s.what, time.Since(s.start).Seconds())
	s.spin++
	pad := ""
	if n := len([]rune(line)); n < s.width {
		pad = strings.Repeat(" ", s.width-n)
	}
	s.width = len([]rune(line))
	fmt.Fprint(s.w, "\r"+line+pad)
}

// clear は回している行を消す（次の描き直しまで）。stderr に何か書く前に呼ぶ。
func (s *spinner) clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearLocked()
}

func (s *spinner) clearLocked() {
	if s.width > 0 {
		fmt.Fprint(s.w, "\r"+strings.Repeat(" ", s.width)+"\r")
		s.width = 0
	}
}

// end は行を止めて消す。何度呼んでもよい。
func (s *spinner) end() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	s.clearLocked()
	s.mu.Unlock()
	close(s.stop)
	<-s.done
}
