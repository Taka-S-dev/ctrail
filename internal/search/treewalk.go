package search

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// treewalk.go はツリーのファイルを、索引の鮮度を見るときと同じ規則で歩く。

// WalkTreeFiles は dir の下のファイルを、索引の鮮度を見るときと同じ規則で歩く（隠しフォルダ、
// 除外したフォルダ、大きな依存物のフォルダを飛ばす）。fn が false を返したらやめる。
// 戻り値は dir を読めたか。
func WalkTreeFiles(dir string, fn func(path string, d fs.DirEntry) bool) bool {
	readable := true
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				readable = false
				return filepath.SkipAll
			}
			return nil
		}
		if d.IsDir() {
			if path != dir && (staleSkipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") || IsExcludedDir(path)) {
				return filepath.SkipDir
			}
			return nil
		}
		if !fn(path, d) {
			return filepath.SkipAll
		}
		return nil
	})
	return readable
}

// NewerSources は、時刻 t より後に変わった（索引の鮮度に数える）ソースの数と、新しい順の
// 最初の max 件を返す（パスは dir からの相対、/ 区切り）。ok はツリーを読めたか。
func NewerSources(dir string, t time.Time, max int) (count int, newest []string, ok bool) {
	type f struct {
		rel string
		at  time.Time
	}
	var all []f
	ok = WalkTreeFiles(dir, func(path string, d fs.DirEntry) bool {
		if !CountsForStaleness(path) {
			return true
		}
		fi, err := d.Info()
		if err != nil || !fi.ModTime().After(t) {
			return true
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return true
		}
		all = append(all, f{rel: filepath.ToSlash(rel), at: fi.ModTime()})
		return true
	})
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	for i, x := range all {
		if i == max {
			break
		}
		newest = append(newest, x.rel)
	}
	return len(all), newest, ok
}
