package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/proc"
)

// includeDirective はソースの #include 1 つ。
type includeDirective struct {
	Line   int    // # のある物理行（1 始まり）
	Name   string // 引用符・山括弧の中身
	System bool   // <...>
}

// scanIncludeDirectives は行の並びから #include を拾う。順向き（GetFileIncludes）と
// 逆向き（IncludersIndex など）が同じこれを使い、両者の答えが食い違わないようにする。
//
// コンパイラの順に、まず行末の \ で行をつなぎ、次にコメントを空白にしてから、
// 行頭の # を見る。複数行の /* */ の中の #include は依存ではない。CodeLines は
// 文字列の中身も消すので使えない（"base.h" の名前が消える）。ここでは文字列は残す。
// #if の条件は見ない（#if 0 の中の #include も数える）。取り込みの一覧はそれでよいが、
// 取り込みを「確かに見える」根拠に使う側は、行（Line）を囲む #if を別に評価する。
func scanIncludeDirectives(lines []string) []includeDirective {
	var out []includeDirective
	inBlock := false
	for i := 0; i < len(lines); i++ {
		start := i
		logical := strings.TrimRight(lines[i], "\r")
		for strings.HasSuffix(logical, `\`) && i+1 < len(lines) {
			i++
			logical = logical[:len(logical)-1] + strings.TrimRight(lines[i], "\r")
		}
		var code string
		code, inBlock = stripComments(logical, inBlock)
		if d, ok := parseIncludeDirective(code); ok {
			d.Line = start + 1
			out = append(out, d)
		}
	}
	return out
}

// stripComments は 1 論理行のコメントを空白にする。inBlock は行の始まりで
// /* */ の中にいるか、戻り値の 2 つ目は行の終わりでまだ中にいるか。
// 文字列と文字定数の中の // や /* はコメントの始まりではない。
func stripComments(s string, inBlock bool) (string, bool) {
	if !inBlock && !strings.Contains(s, "/") {
		return s, false
	}
	var b strings.Builder
	b.Grow(len(s))
	for j := 0; j < len(s); j++ {
		c := s[j]
		if inBlock {
			if c == '*' && j+1 < len(s) && s[j+1] == '/' {
				inBlock = false
				j++
				b.WriteByte(' ')
			}
			continue
		}
		switch {
		case c == '/' && j+1 < len(s) && s[j+1] == '/':
			return b.String(), false
		case c == '/' && j+1 < len(s) && s[j+1] == '*':
			inBlock = true
			j++
		case c == '"' || c == '\'':
			// 閉じるまでそのまま写す（中の // や /* はコメントではない）
			k := j + 1
			for k < len(s) && s[k] != c {
				if s[k] == '\\' {
					k++
				}
				k++
			}
			if k >= len(s) {
				k = len(s) - 1
			}
			b.WriteString(s[j : k+1])
			j = k
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), inBlock
}

// parseIncludeDirective はコメントを除いた 1 論理行が #include なら、その名前を返す。
// # は行頭（空白の後）に限る。行の途中の "#include" は指令ではない。
func parseIncludeDirective(code string) (includeDirective, bool) {
	s := strings.TrimLeft(code, " \t\f\v")
	if !strings.HasPrefix(s, "#") {
		return includeDirective{}, false
	}
	s = strings.TrimLeft(s[1:], " \t\f\v")
	if !strings.HasPrefix(s, "include") {
		return includeDirective{}, false
	}
	s = strings.TrimLeft(s[len("include"):], " \t\f\v")
	if s == "" {
		return includeDirective{}, false
	}
	var closer byte
	switch s[0] {
	case '"':
		closer = '"'
	case '<':
		closer = '>'
	default:
		return includeDirective{}, false // #include FOO_H（マクロ）や #include_next
	}
	end := strings.IndexByte(s[1:], closer)
	if end <= 0 {
		return includeDirective{}, false
	}
	return includeDirective{Name: s[1 : 1+end], System: closer == '>'}, true
}

// errNoIncludeFiles は needle を含むファイルが 1 つも無かったこと（rg の終了コード 1）。
var errNoIncludeFiles = errors.New("no files")

// readIncludeDirectives は root の下で globs に当たり、needle（固定文字列）を含む
// ファイルを rg で選び、それぞれの #include を scanIncludeDirectives で読む。
// キーは rg が返したファイルのパス。
//
// 行の一致だけを rg に任せると、複数行のコメントの中の #include を区別できない。
// 候補のファイルを rg で絞ってから、ファイルごとに頭から読む（postgres の全体で
// 数百ミリ秒。読むのは入出力待ちが主なので、コア数より多く並べる）。
func readIncludeDirectives(ctx context.Context, root string, globs []string, needle string) (map[string][]includeDirective, error) {
	args := []string{"--files-with-matches", "--fixed-strings"}
	for _, g := range globs {
		args = append(args, "--iglob", g)
	}
	args = append(args, "--", needle, root)
	cmd := proc.CommandContext(ctx, "rg", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			// rg が無ければ自分でツリーを歩いて同じファイルを選ぶ
			files := walkFilesContaining(root, globs, needle)
			if len(files) == 0 {
				return nil, errNoIncludeFiles
			}
			return scanIncludeFiles(files), nil
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return nil, fmt.Errorf("rg: %v\n%s", err, stderr.String())
		}
		switch exitErr.ExitCode() {
		case 1:
			return nil, errNoIncludeFiles
		case 2:
			// 読めないファイルがあっただけでも 2 になる。出た一覧は使う
			if stdout.Len() == 0 {
				return nil, fmt.Errorf("rg: %v\n%s", err, stderr.String())
			}
		default:
			return nil, fmt.Errorf("rg: %v\n%s", err, stderr.String())
		}
	}
	return scanIncludeFiles(strings.Split(strings.TrimSpace(stdout.String()), "\n")), nil
}

// walkFilesContaining は rg を使わずに、root の下で globs（*.c のような名前の形、大文字小文字を
// 問わない。! で始まるものは外す）に当たり、needle を含むファイルを集める。
func walkFilesContaining(root string, globs []string, needle string) []string {
	var files []string
	WalkTreeFiles(root, func(path string, _ fs.DirEntry) bool {
		base := strings.ToLower(filepath.Base(path))
		in := false
		for _, g := range globs {
			g = strings.ToLower(g)
			if neg := strings.TrimPrefix(g, "!"); neg != g {
				if ok, _ := filepath.Match(neg, base); ok {
					return true
				}
				continue
			}
			if ok, _ := filepath.Match(g, base); ok {
				in = true
			}
		}
		if !in || IsExcluded(path) {
			return true
		}
		if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte(needle)) {
			files = append(files, path)
		}
		return true
	})
	return files
}

// scanIncludeFiles はファイルごとに #include を読む。キーは渡したパス。
func scanIncludeFiles(files []string) map[string][]includeDirective {
	out := make(map[string][]includeDirective, len(files))
	var mu sync.Mutex
	work := make(chan string)
	var wg sync.WaitGroup
	for w := 0; w < min(2*runtime.NumCPU(), 32); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range work {
				lines, err := readLines(f)
				if err != nil {
					continue
				}
				ds := scanIncludeDirectives(lines)
				mu.Lock()
				out[f] = ds
				mu.Unlock()
			}
		}()
	}
	for _, f := range files {
		if f = strings.TrimRight(f, "\r"); f != "" {
			work <- f
		}
	}
	close(work)
	wg.Wait()
	return out
}
