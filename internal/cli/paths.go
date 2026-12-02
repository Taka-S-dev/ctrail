package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 利用者が端末で打つパスは、今いるフォルダからの相対（シェルの補完もそう書く）。答えの
// パスはルートからの相対なので、そのまま渡し返されることも多い。今いるフォルダがルートの
// 中にあるときは、相対パスをまず今いるフォルダから読み、そこに無ければルートから読む
// （--config と同じ順）。両方にあって違うものを指すときは、今いるフォルダのほうを取り、
// そう言う。

// getwd は今いるフォルダ（テストで差し替える）。
var getwd = os.Getwd

// localPath は位置引数やフラグのパス p を、エンジンに渡す形（ルートからの相対、/ 区切り）
// にする。今いるフォルダがルートの外、p が絶対パス、今いるフォルダから読んでも無いとき
// は、p をそのまま返す（エンジンがルートから読む）。
func (c *call) localPath(p string) string {
	if p == "" || c.eng == nil || filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return p
	}
	wd, err := getwd()
	if err != nil {
		return p
	}
	root := c.eng.Root
	wdRel, err := filepath.Rel(root, wd)
	if err != nil || wdRel == "." || wdRel == ".." || strings.HasPrefix(wdRel, ".."+string(filepath.Separator)) {
		// ルートそのものか、ルートの外にいる
		return p
	}
	local := filepath.Join(wd, filepath.FromSlash(p))
	if _, err := os.Stat(local); err != nil {
		return p
	}
	rel, err := filepath.Rel(root, local)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	rel = filepath.ToSlash(rel)
	if rel == filepath.ToSlash(filepath.Clean(filepath.FromSlash(p))) {
		return rel
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err == nil && filepath.Clean(p) != "." {
		// 回っている表示を消してから言う（c.note）
		c.note(fmt.Sprintf("note: %s is read from the current folder (%s); the root has a %s too (give its full path to read that one)", p, rel, p))
	}
	return rel
}

// localLoc は FILE:LINE と FILE:A-B の FILE を localPath で直す。行の無いものは、needLine
// なら名前（palloc）としてそのまま返し、そうでなければファイルとして直す。
func (c *call) localLoc(s string, needLine bool) string {
	file, start, end := splitLoc(s)
	if start == 0 {
		if needLine {
			return s
		}
		return c.localPath(s)
	}
	out := c.localPath(file) + fmt.Sprintf(":%d", start)
	if end > 0 {
		out += fmt.Sprintf("-%d", end)
	}
	return out
}

// dirAlias は位置引数の DIR を取るコマンド（unused、hubs、...）にも --dir を足す。ほかの
// コマンドと同じ書き方で範囲を渡せるように。
func (c *call) dirAlias() {
	c.fs.String("dir", "", "the same as the DIR argument (only under this directory or file)")
}

// scopeFlag は --dir を位置引数の DIR に入れる。両方を違う値で渡されたら使い方の誤り。
func (c *call) scopeFlag(scope *string) error {
	f := c.fs.Lookup("dir")
	if f == nil || f.Value.String() == "" {
		return nil
	}
	d := f.Value.String()
	if *scope != "" && *scope != d {
		return usageError(c.name + ": pass the folder once, as DIR or --dir (got " + *scope + " and --dir " + d + ")")
	}
	*scope = d
	return nil
}
