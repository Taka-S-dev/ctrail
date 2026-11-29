package search

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ConstTag は tags の中の定数1つ（enum のメンバー e か #define d）。
// 値から名前を引くには候補を全部並べる必要があり、1つずつ定義を引くと
// カーネル規模で終わらないので、tags を1回なめて集める。
type ConstTag struct {
	Name  string
	File  string // 絶対パス
	Line  int
	Kind  byte   // 'e' / 'd'
	Scope string // e の所属する enum（enum:X の X。無名は __anon...）
	// Text は定義行（パターンから。空白は1つに畳む）。#define のパターンは名前までしか
	// 無いので、値はファイルから読む。行がずれたときに探し直す手掛かりに使う
	Text string
}

// CtagsConstants は tags から e と d の行を集める。prefix が空でなく tags が名前順なら
// 二分探索でその名前の範囲だけを読む。
func CtagsConstants(dir, prefix string) ([]ConstTag, error) {
	tagsPath := filepath.Join(dir, "tags")
	f, err := os.Open(tagsPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ranged, partial := false, false
	if prefix != "" && ctagsReadSortedFlag(tagsPath) == 1 {
		fi, err := f.Stat()
		if err != nil {
			return nil, err
		}
		start := ctagsFindStart(f, fi.Size(), prefix)
		if _, err := f.Seek(start, 0); err != nil {
			return nil, err
		}
		ranged, partial = true, start > 0
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 256*1024), 256*1024)
	pfx := []byte(prefix)
	excluded := map[string]bool{}
	memo := dirVerdicts{}
	var out []ConstTag
	for sc.Scan() {
		if partial {
			partial = false // 二分探索の位置は行の途中なので、最初の行は読み捨てる
			continue
		}
		b := sc.Bytes()
		if len(b) == 0 || b[0] == '!' {
			continue
		}
		tab := bytes.IndexByte(b, '\t')
		if tab <= 0 {
			continue
		}
		name := b[:tab]
		if len(pfx) > 0 && !bytes.HasPrefix(name, pfx) {
			if ranged && bytes.Compare(name, pfx) > 0 {
				break
			}
			continue
		}
		ext := bytes.LastIndex(b, []byte(";\"\t"))
		if ext < 0 {
			continue
		}
		fields := b[ext+3:]
		if len(fields) < 1 || (fields[0] != 'e' && fields[0] != 'd') || (len(fields) > 1 && fields[1] != '\t') {
			continue
		}
		rest := b[tab+1 : ext]
		tab2 := bytes.IndexByte(rest, '\t')
		if tab2 < 0 {
			continue
		}
		file, addr := string(rest[:tab2]), string(rest[tab2+1:])
		ct := ConstTag{Name: string(name), Kind: fields[0]}
		for _, ef := range strings.Split(string(fields), "\t") {
			if v, ok := strings.CutPrefix(ef, "line:"); ok {
				ct.Line, _ = strconv.Atoi(v)
			} else if v, ok := strings.CutPrefix(ef, "enum:"); ok {
				ct.Scope = v
			}
		}
		if ct.Line == 0 {
			continue
		}
		if !ctagsIsCFile(file) {
			continue
		}
		// tags は信用できない入力。ほかの索引の欄と同じく、UNC・ツリーの外・../ で抜ける
		// パスとリンクでツリーの外に出るものは捨てる（後でこのファイルを開いて値を読む）
		abs, ok := tagsFilePath(dir, strings.TrimPrefix(filepath.ToSlash(file), "./"))
		if !ok || !indexedFileInTreeMemo(dir, abs, memo) {
			continue
		}
		ex, seen := excluded[abs]
		if !seen {
			ex = IsExcluded(abs)
			excluded[abs] = ex
		}
		if ex {
			continue
		}
		ct.File = abs
		ct.Text = ctagsPatternText(addr)
		out = append(out, ct)
	}
	return out, sc.Err()
}
