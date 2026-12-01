//go:build !windows

package cli

import "os"

// isNullDevice は f が /dev/null か。
func isNullDevice(_ *os.File, fi os.FileInfo) bool {
	null, err := os.Stat(os.DevNull)
	return err == nil && os.SameFile(fi, null)
}
