package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

func writeState(t *testing.T, root string, s engine.IndexState) {
	t.Helper()
	dir := filepath.Join(root, ".ctrail")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(dir, engine.IndexStateFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// 終わった索引づくりは、結果を出してすぐ抜ける（失敗なら開けておく待ちを呼ぶ）。
func TestWatchShowsFinishedBuild(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	for _, ok := range []bool{true, false} {
		writeState(t, root, engine.IndexState{PID: 1, Started: now, Updated: now, Done: true,
			Progress: []engine.IndexStateProgress{{IndexProgress: engine.IndexProgress{Index: "gtags", Phase: "done", Done: 3, Final: true}}},
			Result:   &engine.IndexResult{Steps: []engine.IndexStep{{Index: "gtags", OK: ok}}}})
		var out bytes.Buffer
		waited := false
		err := watchIndex(context.Background(), root, &out, false, watchOptions{untilDone: true, since: now, wait: func(io.Writer) { waited = true }})
		if err != nil {
			t.Fatal(err)
		}
		if waited == ok {
			t.Errorf("ok=%v: waited=%v (want a wait only after a failure)", ok, waited)
		}
		if !strings.Contains(out.String(), "gtags done 3 files") {
			t.Errorf("ok=%v: output %q lacks the progress line", ok, out.String())
		}
	}
}

// 知らせが途絶えて終わりの印の無い索引づくりは、止まったと言う。
func TestWatchSaysAStoppedBuildStopped(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-time.Minute)
	writeState(t, root, engine.IndexState{PID: 42, Started: old, Updated: old})
	var out bytes.Buffer
	if err := watchIndex(context.Background(), root, &out, false, watchOptions{untilDone: true, since: old, wait: func(io.Writer) {}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "stopped without finishing") {
		t.Fatalf("output %q", out.String())
	}
}

// 窓を開く前に終わっていた古い索引づくりは、窓に出さない。
func TestWatchIgnoresOlderBuilds(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-time.Hour)
	writeState(t, root, engine.IndexState{PID: 1, Started: old, Updated: old, Done: true, Result: &engine.IndexResult{}})
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	if err := watchIndex(ctx, root, &out, false, watchOptions{untilDone: true, since: time.Now(), wait: func(io.Writer) {}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "waiting for an index build") || strings.Contains(out.String(), "finished") {
		t.Fatalf("output %q", out.String())
	}
}

// 捨て先（NUL、/dev/null）は端末ではない。出力を捨てて動かすエージェントにも窓を開くため。
func TestNullDeviceIsNotATerminal(t *testing.T) {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Fatal("the null device reads as a terminal")
	}
}

// 進み具合のファイルに仕込まれた端末の制御文字は、窓に出さない。未来の時刻のものは使わない。
func TestWatchStripsControlCharacters(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	writeState(t, root, engine.IndexState{PID: 1, Started: now, Updated: now, Done: true,
		Progress: []engine.IndexStateProgress{{IndexProgress: engine.IndexProgress{Index: "gtags\x1b]0;owned\x07", Phase: "done", Final: true}}},
		Result:   &engine.IndexResult{Steps: []engine.IndexStep{{Index: "gtags", OK: true, Message: "ok\x1b[2J"}}}})
	var out bytes.Buffer
	if err := watchIndex(context.Background(), root, &out, false, watchOptions{untilDone: true, since: now, wait: func(io.Writer) {}}); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out.String(), 0x1b) || strings.ContainsRune(out.String(), 0x07) {
		t.Fatalf("control characters reached the output: %q", out.String())
	}
	future := now.Add(time.Hour)
	writeState(t, root, engine.IndexState{PID: 1, Started: future, Updated: future, Done: true, Result: &engine.IndexResult{}})
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	out.Reset()
	watchIndex(ctx, root, &out, false, watchOptions{untilDone: true, since: now, wait: func(io.Writer) {}})
	if strings.Contains(out.String(), "finished") {
		t.Fatalf("a state from the future was used: %q", out.String())
	}
}
