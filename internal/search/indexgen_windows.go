//go:build windows

package search

import (
	"os"
	"syscall"
)

// fileIdentity は Windows ではファイルの作成時刻で代える（stat で取れる属性に番号は無い）。
// 置き換え（別に書いて名前を付け替える）では作成時刻が変わる。
func fileIdentity(fi os.FileInfo) uint64 {
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		return uint64(d.CreationTime.HighDateTime)<<32 | uint64(d.CreationTime.LowDateTime)
	}
	return 0
}
