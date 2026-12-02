package cli

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// 長くかかる問いの行は、出し始めた後、終わりに消してから答えを出す。速い問いには何も出さない
func TestSpinnerClearsItsLine(t *testing.T) {
	defer func(d time.Duration) { spinnerAfter = d }(spinnerAfter)

	var fast lockedBuf
	spinnerAfter = time.Hour
	startSpinner(&fast, "callers x").end()
	if fast.String() != "" {
		t.Errorf("a fast question printed %q", fast.String())
	}

	var w lockedBuf
	spinnerAfter = 0
	s := startSpinner(&w, "callers heap_insert")
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(w.String(), "callers heap_insert ...") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	s.end()
	s.end() // 2 度目は何もしない
	out := w.String()
	if !strings.Contains(out, "callers heap_insert ...") || !strings.HasSuffix(out, "\r") || strings.HasSuffix(out, "...\r") {
		t.Errorf("spinner output %q: want the line, then a cleared line", out)
	}
}
