package search

import (
	"bufio"
	"bytes"
	"context"
	"path/filepath"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/proc"
)

// coverage.go は索引に入らないファイルを数える（status --coverage）。

// GtagsIndexedPaths は gtags の索引（GPATH）に入っているソースのパスを返す（dir からの相対、
// / 区切り、FileKey で比べる形）。global が動かなければ err。
func GtagsIndexedPaths(ctx context.Context, dir string) (map[string]bool, error) {
	cmd := proc.CommandContext(ctx, resolveGlobalBin(), "-P")
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		p := strings.TrimSpace(sc.Text())
		if p == "" {
			continue
		}
		paths[FileKey(filepath.ToSlash(strings.TrimPrefix(p, "./")))] = true
	}
	return paths, nil
}

// coverageExts は、C/C++ のソースでなくても C のコードを持つか C に変換されることが多い
// 拡張子（索引に入らないと、そこにある呼び出しや定義が見えない）。
var coverageExts = map[string]bool{
	".y": true, ".l": true, ".ypp": true, ".lpp": true, // yacc / lex
	".pc": true, ".pgc": true, ".ec": true, ".sqc": true, // 埋め込み SQL（Pro*C、ECPG、Informix、DB2）
	".def": true, ".x": true, ".tbl": true, // X マクロの表、rpcgen
	".s": true, ".asm": true, // アセンブラ（関数の入口が書かれる）
	".cu": true, ".m": true, ".mm": true, // CUDA、Objective-C
}

// SourceLike は、索引に入っているかを数えるべきファイルか（C/C++ の拡張子、または
// C のコードを持つことが多い拡張子）。大文字小文字は問わない（.S もアセンブラ）。
func SourceLike(path string) bool {
	return KindOf(path) != KindOther || coverageExts[strings.ToLower(filepath.Ext(path))]
}
