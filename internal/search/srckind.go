package search

import (
	"path/filepath"
	"sort"
	"strings"
)

// 拡張子による C/C++ のファイルの分類。機能ごとに別の一覧を持つと、ある機能だけが
// .hxx や .cxx を見落とす（鮮度の判定は .hxx を見ず、逆向きの #include は .cxx
// から辿れなかった）。分類はここで 1 つにし、機能ごとの違いは下の表のとおり
// 意図して決める。
//
//	種類          拡張子                       鮮度  #include を読む  <...> の候補
//	翻訳単位      .c .cc .cpp .cxx .c++         ○    ○              ×
//	ヘッダー      .h .hh .hpp .hxx .h++         ○    ○              ○
//	取り込み断片  .inc .inl .ipp .tcc           ×    ○              ○
//	その他        上記以外（拡張子なしを含む）  ×    ×              ×
//
// 鮮度は「索引に入るファイル」が索引より新しいかを見る。gtags は既定で取り込み断片を
// 索引にしないので、断片を数えると作り直しても古いままになる。取り込み断片は自分で
// #include を書くことも、#include されることもある。拡張子なしのヘッダー（C++ 標準の
// <vector> など）はツリーの外にあるのが普通なので候補にしない。
//
// 拡張子は大文字小文字を区別せずに見る（FOO.H も、大文字の .C も C/C++）。
type SourceKind uint8

const (
	KindOther    SourceKind = iota
	KindUnit                // 翻訳単位（コンパイルの単位になるソース）
	KindHeader              // ヘッダー
	KindFragment            // #include で取り込む断片（.inc / .inl など）
)

var sourceKindByExt = map[string]SourceKind{
	".c": KindUnit, ".cc": KindUnit, ".cpp": KindUnit, ".cxx": KindUnit, ".c++": KindUnit,
	".h": KindHeader, ".hh": KindHeader, ".hpp": KindHeader, ".hxx": KindHeader, ".h++": KindHeader,
	".inc": KindFragment, ".inl": KindFragment, ".ipp": KindFragment, ".tcc": KindFragment,
}

// KindOf はファイル名の拡張子からの分類を返す。
func KindOf(path string) SourceKind {
	return sourceKindByExt[strings.ToLower(filepath.Ext(path))]
}

// CountsForStaleness は、索引より新しければ「索引が古い」と言うべきファイルか。
// .java は gtags が索引にするので、これまでどおり数える。
func CountsForStaleness(path string) bool {
	switch KindOf(path) {
	case KindUnit, KindHeader:
		return true
	}
	return strings.EqualFold(filepath.Ext(path), ".java")
}

// includeReaderGlobs は #include を読むファイルの glob（rg の --iglob に渡す）。
func includeReaderGlobs() []string {
	return globsFor(func(k SourceKind) bool { return k != KindOther })
}

// includeTargetGlobs は <...> の候補になるファイルの glob。
func includeTargetGlobs() []string {
	return globsFor(func(k SourceKind) bool { return k == KindHeader || k == KindFragment })
}

// globsFor は分類に当てはまる拡張子の rg 用の glob（*.c など）を返す。
func globsFor(keep func(SourceKind) bool) []string {
	var out []string
	for ext, k := range sourceKindByExt {
		if keep(k) {
			out = append(out, "*"+ext)
		}
	}
	sort.Strings(out)
	return out
}
