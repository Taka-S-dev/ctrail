package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// cleanError は利用者に見せる誤りの文。OS の生の文（"GetFileAttributesEx C:\...: The system
// cannot find the file specified."、"read C:\...: Incorrect function."）を、ルートからの
// パス（/ 区切り）と何が悪いかの短い文に直す。ほかの誤りはそのまま。
func cleanError(err error, root string) string {
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		return err.Error()
	}
	p := filepath.ToSlash(pe.Path)
	if root != "" {
		if rel, rerr := filepath.Rel(root, pe.Path); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			p = filepath.ToSlash(rel)
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		where := ""
		if root != "" {
			where = " under the root " + filepath.ToSlash(root)
		}
		return p + ": no such file or folder" + where
	case errors.Is(err, fs.ErrPermission):
		return p + ": permission denied"
	}
	if fi, serr := os.Stat(pe.Path); serr == nil && fi.IsDir() {
		return p + " is a folder; pass a file"
	}
	return p + ": cannot " + pe.Op + ": " + pe.Err.Error()
}
