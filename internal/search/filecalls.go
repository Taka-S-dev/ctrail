package search

import "strings"

// FuncCalls は1つの関数の本体にある呼び出し（名前と形ごとに最初の行）。
type FuncCalls struct {
	FuncRange
	Calls []CalleeHit
}

// FileCalls は file の関数ごとの呼び出しを、読んだ行と一緒に返す（ファイルスコープの
// 初期化子は除く）。関数ごとに FindCallees を呼ぶと、そのたびにファイル全体からコードだけの
// 行を作り直すので、呼び出しのグラフを作るときはこれで1ファイル1回にする。種別（ctags）は
// 付けない。
func FileCalls(file string) ([]string, []FuncCalls, error) {
	lines, err := CachedLines(file)
	if err != nil {
		return nil, nil, err
	}
	code := codeOnlyLines(lines)
	var out []FuncCalls
	for _, sp := range scanFuncSpans(code) {
		if sp.Table {
			continue
		}
		// 本体は最初の { から（シグネチャを読むと関数自身が呼び出し先になる）
		first := sp.Start
		for ln := sp.Start; ln <= sp.End && ln <= len(code); ln++ {
			if strings.Contains(code[ln-1], "{") {
				first = ln
				break
			}
		}
		calls := scanCalleesIn(lines, code, first, sp.End)
		// `int f(void) {` のように { がシグネチャと同じ行にあると、その行の f( を拾う
		kept := calls[:0]
		for _, h := range calls {
			if h.Name == sp.Name && h.CallLine == first && SignatureOnLine(code[first-1], sp.Name) {
				continue
			}
			kept = append(kept, h)
		}
		out = append(out, FuncCalls{FuncRange: FuncRange(sp), Calls: kept})
	}
	return lines, out, nil
}

// SignatureOnLine は、コードの行 l で name( が最初の { より前にあるか（関数の見出しと
// 本体の { が同じ行にある形）。その行の name( は自分自身の呼び出しではない。
func SignatureOnLine(l, name string) bool {
	brace := strings.Index(l, "{")
	if brace < 0 {
		return false
	}
	head := l[:brace]
	for i := strings.Index(head, name); i >= 0; {
		before := i == 0 || !isIdentByte(head[i-1])
		rest := strings.TrimLeft(head[i+len(name):], " \t")
		if before && strings.HasPrefix(rest, "(") {
			return true
		}
		j := strings.Index(head[i+1:], name)
		if j < 0 {
			break
		}
		i += 1 + j
	}
	return false
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
