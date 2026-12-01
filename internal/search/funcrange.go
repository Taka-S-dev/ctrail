package search

import (
	"os"
	"sync"
)

// FuncRange は関数定義 1 つが占める行範囲（1-indexed）。
type FuncRange struct {
	Name  string
	Start int
	End   int
	// Table は関数ではなく、ファイルスコープの初期化子（関数ポインタの表など）であること
	Table bool
	// Grammar は関数ではなく、yacc / lex の規則のアクションであること（grammar.go）
	Grammar bool
}

// FunctionRanges は lines に含まれる関数定義の範囲を Start 昇順で返す。
func FunctionRanges(lines []string) []FuncRange {
	return rangesOf(scanFuncSpans(codeOnlyLines(lines)))
}

// fileRanges は FunctionRanges の、ファイルの種類を見る形（yacc / lex のアクションも入る）。
func fileRanges(file string, lines []string) []FuncRange {
	return rangesOf(fileSpans(file, codeOnlyLines(lines)))
}

func rangesOf(spans []funcSpan) []FuncRange {
	out := make([]FuncRange, 0, len(spans))
	for _, sp := range spans {
		out = append(out, FuncRange(sp))
	}
	return out
}

// funcRangeCache はファイルごとの関数の範囲の控え（更新時刻で捨てる）。呼び出し元の一覧や
// 条件の付け足しで、同じファイルの範囲を何度も引くため。
var funcRangeCache = struct {
	sync.Mutex
	m map[string]funcRangeEntry
}{m: map[string]funcRangeEntry{}}

type funcRangeEntry struct {
	stamp  fileStamp
	ranges []FuncRange
}

const funcRangeCacheMax = 4000

// CachedFunctionRanges は file の関数の範囲を返す（FunctionRanges を更新時刻で控える）。
func CachedFunctionRanges(file string) []FuncRange {
	info, err := os.Stat(file)
	if err != nil {
		return nil
	}
	funcRangeCache.Lock()
	stamp := stampOf(info)
	if e, ok := funcRangeCache.m[file]; ok && e.stamp == stamp {
		funcRangeCache.Unlock()
		return e.ranges
	}
	funcRangeCache.Unlock()
	lines, err := CachedLines(file)
	if err != nil {
		return nil
	}
	r := fileRanges(file, lines)
	funcRangeCache.Lock()
	if len(funcRangeCache.m) >= funcRangeCacheMax {
		funcRangeCache.m = map[string]funcRangeEntry{}
	}
	funcRangeCache.m[file] = funcRangeEntry{stamp: stamp, ranges: r}
	funcRangeCache.Unlock()
	return r
}
