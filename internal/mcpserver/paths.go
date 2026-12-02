package mcpserver

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// MCP のツールに渡されるパス（file、diff_file、dir、scope、focus）は、ルートの下に限る。
// サーバーはエージェントが組み立てた引数をそのまま受けるので、../ や絶対パスで木の外の
// ファイルを読めると、木と関係のないファイル（鍵や設定）の中身を答えに出してしまう。
// CLI は人が自分の手で打つので、この制限は掛けない。

// pathArgs はルートの下に限る引数。must は、在ることを先に確かめるもの。
var pathArgs = []struct {
	name string
	must bool
}{{"file", true}, {"diff_file", true}, {"dir", false}, {"scope", false}, {"focus", false}}

// within は p が base かその下にあるか（どちらも Clean 済みの絶対パス）。
func within(base, p string) bool {
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// inRoot は引数のパス p（ルートからの相対か絶対）がルートの下にあるかを確かめ、リンクを
// たどった本当のパスを返す。木の外かどうかは、ファイルを見る前に字面で決める（外のパスが
// 在るかどうかを答えから知られないように）。字面で中でも、リンクの先が外なら断る。
// must なら、無いパスを断る。そうでなければ、無いパスは字面のまま返す。
func inRoot(e *engine.Engine, p string, must bool) (string, error) {
	abs := e.Abs(p)
	root := filepath.Clean(e.Root)
	outside := fmt.Errorf("%s is outside the root; only paths under the root can be used (relative paths are joined with the root)", p)
	if !within(root, abs) {
		return "", outside
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if _, serr := os.Stat(abs); serr == nil {
			// 在るのにたどれない（Windows のジャンクションなど）。行き先が分からないので断る
			return "", fmt.Errorf("%s goes through a link that could not be followed; only paths under the root can be used", p)
		}
		if must {
			return "", errors.New(p + " not found (relative paths are joined with the root, not the working directory)")
		}
		return abs, nil
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	if !within(realRoot, real) {
		return "", outside
	}
	return real, nil
}

// maxDiffSize は impact_diff の diff_file の大きさの上限（テストで下げる）。
var maxDiffSize int64 = 16 << 20

// readDiffFile は diff_file を読む。ルートの下のふつうのファイルで、maxDiffSize までに限る
// （/dev/zero や FIFO を渡されると、読み終わらないか、メモリを使い切る）。
func readDiffFile(e *engine.Engine, p string) (string, error) {
	real, err := inRoot(e, p, true)
	if err != nil {
		return "", err
	}
	f, err := os.Open(real)
	if err != nil {
		return "", errors.New(p + " could not be read (relative paths are joined with the root)")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", errors.New(p + " is not a regular file; pass a patch file under the root")
	}
	if fi.Size() > maxDiffSize {
		return "", fmt.Errorf("%s is too large for a patch (%d bytes; the most is %d MB)", p, fi.Size(), maxDiffSize>>20)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxDiffSize+1))
	if err != nil {
		return "", errors.New(p + " could not be read (relative paths are joined with the root)")
	}
	if int64(len(b)) > maxDiffSize {
		return "", fmt.Errorf("%s is too large for a patch (the most is %d MB)", p, maxDiffSize>>20)
	}
	return string(b), nil
}
