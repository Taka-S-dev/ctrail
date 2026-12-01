package search

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
)

// CtagsNamesWithPrefix は tags にある名前のうち prefix で始まるものを、重複を除いて
// 名前の順に limit 個まで返す。名前の順に並んだ tags（!_TAG_FILE_SORTED 1）だけを
// 二分探索で引き、並んでいない tags や索引の無いツリーでは何も返さない（ok=false）。
// 見つからない名前に近い名前を示すためのもので、全件を読まずに済む範囲だけを読む。
func CtagsNamesWithPrefix(dir, prefix string, limit int) (names []string, ok bool) {
	tagsPath := filepath.Join(dir, "tags")
	if prefix == "" || ctagsReadSortedFlag(tagsPath) != 1 {
		return nil, false
	}
	f, err := os.Open(tagsPath)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false
	}
	start := ctagsFindStart(f, fi.Size(), prefix)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false
	}
	r := bufio.NewReaderSize(f, 256*1024)
	if start > 0 {
		if _, err := readTagLine(r); err != nil {
			return nil, true
		}
	}
	p := []byte(prefix)
	var last []byte
	for len(names) < limit {
		b, rerr := readTagLine(r)
		if len(b) > 0 && b[0] != '!' {
			if tab := bytes.IndexByte(b, '\t'); tab > 0 {
				name := b[:tab]
				if bytes.HasPrefix(name, p) {
					if !bytes.Equal(name, last) {
						names = append(names, string(name))
						last = []byte(names[len(names)-1])
					}
				} else if bytes.Compare(name, p) > 0 {
					break
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	return names, true
}
