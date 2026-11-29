//go:build !windows

package search

import (
	"os"
	"syscall"
)

// fileIdentity はファイルの番号（inode）を返す。置き換えで変わる。
func fileIdentity(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}
