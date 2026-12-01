package search

import (
	"strings"
)

// Symbol は関数シンボルを表す。
type Symbol struct {
	Name      string `json:"name"`
	Detail    string `json:"detail"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// ExtractSymbols はファイルから関数シンボル一覧を返す。
// 範囲は FunctionRanges と同じ走査（コメント・文字列を落とし、ブレース深度で数える）から
// 取る。行ごとの字面で探すと、GNU 形式（戻り値の型が前の行）や引数が何行にも渡る
// シグネチャを取りこぼし、折り返した if の条件 `if (A(x) ||` を関数と取り違える
// （postgres の heapam.c で heap_insert が消え、Assert が関数として出た）。
func ExtractSymbols(filePath string) ([]Symbol, error) {
	lines, err := cachedLines(filePath)
	if err != nil {
		return nil, err
	}
	return symbolsFromRanges(lines, CachedFunctionRanges(filePath)), nil
}

func extractSymbols(lines []string) []Symbol {
	return symbolsFromRanges(lines, FunctionRanges(lines))
}

// symbolsFromRanges は関数の範囲をシンボルにする。初期化子の表と文法のアクションは関数ではないので除く。
// 開始行は名前のある行にする（定義の行として索引や ctags が返すのと同じ行）。
// 戻り値の型だけの行（`static void`）を開始行にすると、名前で引いた定義の行とずれる。
func symbolsFromRanges(lines []string, frs []FuncRange) []Symbol {
	out := make([]Symbol, 0, len(frs))
	for _, fr := range frs {
		if fr.Table || fr.Grammar {
			continue
		}
		nl := funcNameLine(lines, fr)
		detail := ""
		if nl >= 1 && nl <= len(lines) {
			detail = strings.TrimSpace(lines[nl-1])
		}
		out = append(out, Symbol{Name: fr.Name, Detail: detail, StartLine: nl, EndLine: fr.End})
	}
	return out
}

// funcNameLine は範囲の中で関数名が `(` の前に最初に出てくる行を返す（見つからなければ Start）。
// C++ の `Foo::bar` は最後の部分で探す。
func funcNameLine(lines []string, fr FuncRange) int {
	name := fr.Name
	if i := strings.LastIndex(name, "::"); i >= 0 {
		name = name[i+2:]
	}
	if name == "" {
		return fr.Start
	}
	for ln := fr.Start; ln <= fr.End && ln <= len(lines); ln++ {
		if identFollowedByParen(lines[ln-1], name) {
			return ln
		}
	}
	return fr.Start
}

// identFollowedByParen は line に識別子 name が単語として現れ、その後ろ（空白を除く）が
// `(` か行末（`(` が次の行にある）かを返す。
func identFollowedByParen(line, name string) bool {
	for from := 0; ; {
		k := strings.Index(line[from:], name)
		if k < 0 {
			return false
		}
		k += from
		end := k + len(name)
		from = end
		if k > 0 && isIdentChar(line[k-1]) {
			continue
		}
		if end < len(line) && isIdentChar(line[end]) {
			continue
		}
		rest := strings.TrimLeft(line[end:], " \t")
		if rest == "" || rest[0] == '(' {
			return true
		}
	}
}
