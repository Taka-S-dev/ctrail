package search

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/proc"
)

// gtagsFiles は gtags が作る索引のファイル。差し替えはこの 3 つをまとめて行う。
var gtagsFiles = []string{"GPATH", "GRTAGS", "GTAGS"}

// gtagsProgressLine は gtags -v の 1 ファイルごとの行。作り直しは " [12] extracting tags of a.c"、
// 差分の更新は " [3/40] extracting tags of a.c" の形で出る。
var gtagsProgressLine = regexp.MustCompile(`^\s*\[(\d+)(?:/(\d+))?\]\s`)

// GtagsBuildIndex は dir の gtags 索引を作り直す。
func GtagsBuildIndex(ctx context.Context, dir string) error {
	return GtagsBuildIndexProgress(ctx, dir, nil)
}

// GtagsBuildIndexProgress は dir の gtags 索引を作り直し、ファイルを 1 つ読むたびに
// onFile(読んだ数, 全体の数) を呼ぶ（全体の数は gtags が出さないので 0）。
//
// 新しい索引は作業フォルダの中で作ってから、できあがったものを差し替える。作っている間も
// 古い索引で答えられ、途中で止まったり失敗したりしても古い索引が壊れずに残る。
func GtagsBuildIndexProgress(ctx context.Context, dir string, onFile func(done, total int)) error {
	// 差し替えた索引は、印の見直しを待たずにすぐ新しい世代にする（失敗しても途中まで
	// 書き換わっているかもしれないので進める）
	defer BumpIndexGen(dir)
	if err := EnsureStateDir(dir); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(StateDir(dir), "gtags-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)

	cmd := proc.CommandContext(ctx, resolveGtagsBin(), "-v", stage)
	cmd.Dir = dir
	tail, err := runWithProgress(cmd, onFile)
	if err != nil {
		if strings.Contains(dir, " ") || isNonASCII(dir) {
			return fmt.Errorf("gtags failed (try a path without spaces or non-ASCII characters): %w%s", err, tail)
		}
		return fmt.Errorf("gtags failed: %w%s", err, tail)
	}
	for _, name := range gtagsFiles {
		if _, err := os.Stat(filepath.Join(stage, name)); err != nil {
			return fmt.Errorf("gtags did not write %s%s", name, tail)
		}
	}
	return ReplaceIndexFiles(ctx, stage, dir, gtagsFiles)
}

// GtagsUpdateIndex は global -u で差分更新する。
func GtagsUpdateIndex(ctx context.Context, dir string) error {
	return GtagsUpdateIndexProgress(ctx, dir, nil)
}

// GtagsUpdateIndexProgress は global -u で差分更新し、更新したファイルごとに
// onFile(読んだ数, 更新するファイルの数) を呼ぶ。差分の更新は索引をその場で書き換える
// （変わったファイルだけなので短い）。
func GtagsUpdateIndexProgress(ctx context.Context, dir string, onFile func(done, total int)) error {
	defer BumpIndexGen(dir)
	cmd := proc.CommandContext(ctx, resolveGlobalBin(), "-uv")
	cmd.Dir = dir
	tail, err := runWithProgress(cmd, onFile)
	if err != nil {
		return fmt.Errorf("global -u failed: %w%s", err, tail)
	}
	return nil
}

// runWithProgress は cmd を動かし、標準エラーと標準出力の gtags の進み具合の行を onFile に
// 渡す。失敗したときに添える、最後の数行を返す。
func runWithProgress(cmd *exec.Cmd, onFile func(done, total int)) (string, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	lines := make(chan string, 64)
	var wg sync.WaitGroup
	for _, r := range []io.Reader{stdout, stderr} {
		wg.Add(1)
		go func(r io.Reader) {
			defer wg.Done()
			sc := bufio.NewScanner(r)
			sc.Buffer(make([]byte, 64*1024), 1024*1024)
			for sc.Scan() {
				lines <- sc.Text()
			}
		}(r)
	}
	go func() { wg.Wait(); close(lines) }()
	var last []string
	for l := range lines {
		last = keepLast(last, l, 3)
		if onFile == nil {
			continue
		}
		if m := gtagsProgressLine.FindStringSubmatch(l); m != nil {
			n, _ := strconv.Atoi(m[1])
			total, _ := strconv.Atoi(m[2])
			onFile(n, total)
		}
	}
	err = cmd.Wait()
	tail := ""
	if err != nil && len(last) > 0 {
		tail = ": " + strings.Join(last, " / ")
	}
	return tail, err
}

func keepLast(last []string, l string, n int) []string {
	if strings.TrimSpace(l) == "" {
		return last
	}
	last = append(last, strings.TrimSpace(l))
	if len(last) > n {
		last = last[len(last)-n:]
	}
	return last
}

// ReplaceIndexFiles は stage にできた索引のファイルで dir の同じ名前のファイルを置き換える。
// Windows では、別のプロセスが古い索引を開いている間は置き換えられないので、少し待って
// やり直す。
func ReplaceIndexFiles(ctx context.Context, stage, dir string, names []string) error {
	for _, name := range names {
		src, dst := filepath.Join(stage, name), filepath.Join(dir, name)
		var err error
		for wait := 50 * time.Millisecond; ; wait *= 2 {
			if err = os.Rename(src, dst); err == nil {
				break
			}
			if wait > 3*time.Second {
				return fmt.Errorf("could not replace %s (is another program reading the index?): %w", name, err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	return nil
}

// gtagsSourceExts は gtags の既定の設定で読むファイルの拡張子（大文字小文字を区別）。
// 作り直しの全体の数を見積もるだけに使う。設定で変えている場合は外れる。
var gtagsSourceExts = map[string]bool{
	".c": true, ".h": true, ".y": true, ".s": true, ".S": true, ".java": true,
	".c++": true, ".cc": true, ".hh": true, ".cpp": true, ".cxx": true, ".hxx": true, ".hpp": true,
	".C": true, ".H": true, ".php": true, ".php3": true, ".phtml": true,
}

// CountGtagsSources は gtags が読みそうなファイルを数える（隠しフォルダは数えない）。
// 進み具合の割合を出すための見積もりで、ctx が切れたらそこまでの数と false を返す。
func CountGtagsSources(ctx context.Context, root string) (int, bool) {
	n := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if gtagsSourceExts[filepath.Ext(d.Name())] {
			n++
		}
		return nil
	})
	return n, !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}
