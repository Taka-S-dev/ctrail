package search

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// RefLine は参照の索引（GRTAGS）にある、名前の出現 1 つ。
type RefLine struct {
	File string // root からの相対（スラッシュ区切り）
	// Abs は File の開いてよい絶対パス（TreeFilePath を通したもの）。ファイルを開くときはこれを使う
	Abs  string
	Line int
}

// 索引も信用できない入力なので、行番号の欄を開くときの上限を持つ。細工した欄
// （`1-2147483647`）で何十億もの行を並べさせない。どのソースも 1000 万行は無い
const (
	dumpMaxLine    = 10_000_000 // これより先の行番号は読まない
	dumpMaxPerItem = 1_000_000  // 1 つの欄（名前とファイルの組）から取る行の数
	dumpMaxTotal   = 5_000_000  // 1 回の読み出しで控える行の数
)

// RefLinesOf は names の参照の行を、参照の索引を 1 回だけ読んで返す。
//
// 名前ごとに global -rx を引くと 1 つ約 90 ms かかり、postgres の src/backend/utils の 4400 関数で
// 6 分を超える。索引のダンプは 1 本の読み出しで、全部の名前の
// 全部の行が入っている（postgres で 2 秒）。ダンプの形は gtags の内部表現なので、読めない
// 行は飛ばし、1 行も読めなければ gtagsDump がエラーにする。
func RefLinesOf(ctx context.Context, root string, names map[string]bool) (map[string][]RefLine, error) {
	type pathOf struct {
		rel, abs string
		checked  bool // abs を確かめたか（names の参照があるファイルだけ確かめる）
		ok       bool
	}
	id2path := map[string]*pathOf{}
	err := gtagsDump(ctx, root, "GPATH", func(l string) {
		p := strings.Split(l, "\t")
		if len(p) < 2 || !strings.HasPrefix(p[0], "./") {
			return
		}
		id := strings.TrimSpace(p[1])
		if id == "" || strings.IndexFunc(id, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return
		}
		rel := strings.TrimPrefix(strings.TrimSpace(p[0]), "./")
		id2path[id] = &pathOf{rel: rel}
	})
	if err != nil {
		return nil, err
	}
	// GPATH も信用できない入力。ツリーの外・UNC・../ で抜ける欄と、リンク（Windows の
	// ジャンクションも）でツリーの外に出るものは使わない。後でファイルを開くのはここで
	// 確かめた絶対パスだけ。確かめるのは names の参照が出てくるファイルだけにし、
	// フォルダの判定は控える（ファイルごとに Lstat を重ねると postgres で 5 秒かかった）
	memo := dirVerdicts{}
	resolve := func(po *pathOf) bool {
		if !po.checked {
			po.checked = true
			if abs, ok := tagsFilePath(root, po.rel); ok && indexedFileInTreeMemo(root, abs, memo) && !IsExcluded(abs) {
				po.abs, po.ok = abs, true
			}
		}
		return po.ok
	}
	out := map[string][]RefLine{}
	compact, compLine := false, false
	total := 0
	err = gtagsDump(ctx, root, "GRTAGS", func(l string) {
		// 行番号を差で縮めた形（COMPACT と COMPLINE）だけを読む。ほかの形を同じに読むと、
		// 行が取れず全部の関数が「使われていない」になる
		switch {
		case strings.HasPrefix(l, " __.COMPACT"):
			compact = true
		case strings.HasPrefix(l, " __.COMPLINE"):
			compLine = true
		}
		if !compact || !compLine {
			return
		}
		sym, id, rest, ok := structEntry(l)
		if !ok || !names[sym] {
			return
		}
		file, ok := id2path[id]
		if !ok || total >= dumpMaxTotal || !resolve(file) {
			return
		}
		for _, n := range decodeDumpLines(rest, min(dumpMaxPerItem, dumpMaxTotal-total)) {
			out[sym] = append(out[sym], RefLine{File: file.rel, Abs: file.abs, Line: n})
			total++
		}
	})
	if err != nil {
		return nil, err
	}
	if !compact || !compLine {
		return nil, errors.New("the reference index is not in the compact form; rebuild it with `ctrail index`")
	}
	if total >= dumpMaxTotal {
		return nil, errors.New("the reference index lists more lines than expected (" + strconv.Itoa(dumpMaxTotal) + "); pass a smaller directory or rebuild the index")
	}
	return out, nil
}

// decodeDumpLines はダンプの行番号の欄（`@n 4131,280,56,576-1`）を行番号にする。
// 最初は行そのもの、後は前の行からの差。`a-b` は差 a の行と、続く b 行。
// 取る行は limit 個まで、行番号は dumpMaxLine まで（越えたらそこで止める）。
func decodeDumpLines(rest string, limit int) []int {
	f := strings.Fields(rest)
	if len(f) == 0 {
		return nil
	}
	field := f[len(f)-1]
	var out []int
	cur := 0
	for _, part := range strings.Split(field, ",") {
		d, run := part, 0
		if i := strings.IndexByte(part, '-'); i > 0 {
			d = part[:i]
			r, err := strconv.Atoi(part[i+1:])
			if err != nil || r < 0 {
				return out
			}
			run = r
		}
		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return out
		}
		cur += n
		if cur > dumpMaxLine || len(out) >= limit {
			return out
		}
		out = append(out, cur)
		for k := 0; k < run; k++ {
			cur++
			if cur > dumpMaxLine || len(out) >= limit {
				return out
			}
			out = append(out, cur)
		}
	}
	return out
}
