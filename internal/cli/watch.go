package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/render"
)

// watchOptions は status --watch の動き方。
type watchOptions struct {
	untilDone bool      // 今の索引づくりが終わったら抜ける（進み具合の窓で使う）
	since     time.Time // これより前に始まった索引づくりは見ない（窓を開く前の古い結果を除く）
	hold      time.Duration
	// wait は失敗を読めるよう窓を開けておく待ち（既定は Enter を待つ）
	wait func(io.Writer)
}

// watchIndex は root の索引づくりの進み具合を w に出し続ける。端末なら 1 行を書き換え、
// そうでなければ変わったときに 1 行ずつ出す。
func watchIndex(ctx context.Context, root string, w io.Writer, tty bool, o watchOptions) error {
	const poll = 500 * time.Millisecond
	if o.wait == nil {
		o.wait = holdOpen
	}
	waitStart := time.Now()
	lastLine, shownDone := "", time.Time{}
	width := 0
	// 端末では、作っている間の行の頭に回る印を付ける。数字が動かない間（ctags の段や、重い
	// ファイルを読んでいる間）も、止まっていないことが分かる
	spin := 0
	if tty {
		fmt.Fprint(w, "\x1b]0;ctrail index\x07") // 窓の題名
	}
	show := func(line string) {
		if line == lastLine {
			return
		}
		lastLine = line
		if !tty {
			fmt.Fprintln(w, line)
			return
		}
		pad := ""
		if n := len([]rune(line)); n < width {
			pad = strings.Repeat(" ", width-n)
		}
		width = len([]rune(line))
		fmt.Fprint(w, "\r"+line+pad)
	}
	endLine := func() {
		if tty && width > 0 {
			fmt.Fprintln(w)
			width, lastLine = 0, ""
		}
	}
	for {
		s, ok := engine.ReadIndexState(root)
		now := time.Now()
		// 進み具合のファイルはツリーの中にあり、誰でも書ける。未来の時刻のものは使わず、
		// 端末に出す文字から制御文字（ESC など）を除く（窓の表示を乗っ取られないため）
		if ok && (s.Started.After(now.Add(time.Minute)) || s.Updated.After(now.Add(time.Minute))) {
			ok = false
		}
		if ok {
			s = sanitizeState(s)
		}
		current := ok && !s.Started.Before(o.since.Add(-2*time.Second))
		switch {
		case !current:
			if o.untilDone && now.Sub(waitStart) > 30*time.Second {
				endLine()
				fmt.Fprintln(w, "no index build started at "+root)
				return nil
			}
			show("waiting for an index build at " + root + " ...")
		case s.Done:
			if !s.Started.Equal(shownDone) {
				shownDone = s.Started
				show(render.IndexProgress(s.Progresses()))
				endLine()
				if s.Result != nil {
					fmt.Fprint(w, render.Index(*s.Result))
				}
				failed := s.Result == nil
				if s.Result != nil {
					for _, st := range s.Result.Steps {
						failed = failed || !st.OK
					}
				}
				if o.untilDone {
					if failed {
						o.wait(w)
						return nil
					}
					fmt.Fprintf(w, "finished at %s; this window closes in %d seconds\n", s.Updated.Format("15:04:05"), int(o.hold.Seconds()))
					sleepCtx(ctx, o.hold)
					return nil
				}
				fmt.Fprintf(w, "finished at %s; waiting for the next build\n", s.Updated.Format("15:04:05"))
			}
		case s.Stopped(now):
			show(render.IndexProgress(s.Progresses()))
			endLine()
			fmt.Fprintf(w, "the build stopped without finishing (process %d gave no sign of life since %s); the old index is still in place\n", s.PID, s.Updated.Format("15:04:05"))
			if o.untilDone {
				o.wait(w)
				return nil
			}
			shownDone = s.Started
		default:
			if tty {
				show(string(spinnerFrames[spin%len(spinnerFrames)]) + " " + render.IndexProgressBar(s.Progresses()))
				spin++
			} else {
				show(render.IndexProgress(s.Progresses()))
			}
		}
		if !sleepCtx(ctx, poll) {
			endLine()
			return nil
		}
	}
}

// isTerminal は w が端末か。捨て先（Windows の NUL、/dev/null）も文字デバイスなので、
// 文字デバイスというだけでは端末と見なさない（出力を捨てて動かすエージェントを、端末で
// 打っている人と取り違えて、進み具合の窓を開かなくなる）。
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	return !isNullDevice(f, fi)
}

// isPipe は w がパイプか（端末・ファイル・捨て先ではない）。シェルから呼ぶエージェントの出力先。
func isPipe(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeNamedPipe != 0
}

// holdOpen は失敗を読めるよう、Enter が押されるか入力が閉じるまで待つ。
func holdOpen(w io.Writer) {
	fmt.Fprintln(w, "press Enter to close this window")
	bufio.NewReader(os.Stdin).ReadString('\n')
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// sanitizeState は、進み具合のファイルから取った文字の制御文字を除く。
func sanitizeState(s engine.IndexState) engine.IndexState {
	ps := make([]engine.IndexStateProgress, len(s.Progress))
	for i, p := range s.Progress {
		p.Index, p.Phase = printable(p.Index), printable(p.Phase)
		ps[i] = p
	}
	s.Progress = ps
	if s.Result != nil {
		r := *s.Result
		r.Steps = append([]engine.IndexStep(nil), r.Steps...)
		for i := range r.Steps {
			r.Steps[i].Index, r.Steps[i].Message = printable(r.Steps[i].Index), printable(r.Steps[i].Message)
		}
		s.Result = &r
	}
	return s
}

// printableText は printable と同じだが、改行とタブは残す（何行かの文のため）。
func printableText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return '?'
		}
		return r
	}, s)
}

// printable は C0・C1 の制御文字と DEL を ? に置き換える。
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return '?'
		}
		return r
	}, s)
}
