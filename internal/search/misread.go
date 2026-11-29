package search

import (
	"regexp"
	"strings"
)

// 型を作る関数形のマクロ（openssl の `STACK_OF(X509) *f(...)`、`LHASH_OF(...)`）を戻り値に
// 書いた関数を、ctags と gtags はマクロの名前の関数の定義として載せる。本当の関数 f は
// 索引に無く、マクロの名前には何十もの偽の定義が付く。C では `M(...)` の後に別の名前と
// `(` が続く行は M の定義になりえないので、その形を読み違えとして見分ける。

// SourceGlob は C/C++ のソースとヘッダー。文字で探す所は既定でこれに絞る（.pod や .html の
// 文章、cscope.out のような生成物に名前と括弧があると、定義や呼び出しに見える）。
const SourceGlob = "*.c,*.h,*.cc,*.cpp,*.cxx,*.c++,*.hpp,*.hh,*.hxx,*.inc,*.inl,*.y,*.l"

var (
	// 引数の宣言（型と名前の組）: `int a`、`const char *s`、`struct rq *rq`
	reParamDecl    = regexp.MustCompile(`[A-Za-z_]\w*[\s*&]+[A-Za-z_]\w*`)
	reMisreadNext  = regexp.MustCompile(`^\s*[*&\s]*([A-Za-z_]\w*)\s*\(`)
	misreadNotName = map[string]bool{
		"const": true, "volatile": true, "override": true, "noexcept": true, "throw": true, "final": true,
		"if": true, "while": true, "for": true, "switch": true, "return": true, "sizeof": true,
	}
)

// MacroMisread は、name の関数の定義とされた行 text が、実は `name(...)` を型に使った
// 別の関数 real の定義かを返す。text が `name(...)` で終わるとき（戻り値の型を前の行に
// 置く書き方）は next で次の行を読む（nil なら判定しない）。
func MacroMisread(name, text string, next func() string) (real string, ok bool) {
	i := identIndex(text, name)
	if i < 0 {
		return "", false
	}
	rest := strings.TrimLeft(text[i+len(name):], " \t")
	if !strings.HasPrefix(rest, "(") {
		return "", false
	}
	depth, j := 0, 0
	for ; j < len(rest); j++ {
		if rest[j] == '(' {
			depth++
		} else if rest[j] == ')' {
			depth--
			if depth == 0 {
				break
			}
		}
	}
	if j >= len(rest) {
		return "", false
	}
	// 括弧の中が引数の並び（`(void)`、`()`、`(int a)`）なら、name は本当の関数で、後ろの
	// `REQUIRES(mu)` は属性（Clang の thread safety の注釈など）
	if inner := strings.TrimSpace(rest[1:j]); LooksLikeParams(inner) {
		return "", false
	}
	after := rest[j+1:]
	// CRLF のファイルでは行末に \r が残る
	if strings.Trim(after, " \t\r*&") == "" {
		if next == nil {
			return "", false
		}
		nl := strings.TrimLeft(next(), " \t")
		// 次の行の名前を本当の関数とみなすのは、戻り値のポインタの * がその行の頭にある
		// （`STACK_OF(X)` の次の `*f(`）か、この行で名前の前に型がある（`void __acquires(l)`
		// の次の `f(`）とき。列 0 にマクロの行が並ぶだけ（`BTF_ID_FLAGS(func, x)` の次の
		// `BTF_KFUNCS_END(y)`）は、どちらも関数の定義ではない
		if !strings.HasPrefix(nl, "*") && strings.TrimSpace(text[:i]) == "" {
			return "", false
		}
		after = after + " " + nl
	}
	m := reMisreadNext.FindStringSubmatch(after)
	if m == nil || m[1] == name || strings.HasPrefix(m[1], "__") || misreadNotName[m[1]] {
		return "", false
	}
	// ポインタの * を挟まずに続く大文字だけの名前（`GUARDED_BY(x)`）は属性のマクロ
	if !strings.Contains(after[:strings.Index(after, m[1])], "*") && strings.ToUpper(m[1]) == m[1] {
		return "", false
	}
	return m[1], true
}

// identIndex は text の中で name が識別子として現れる最初の位置（無ければ -1）。
func identIndex(text, name string) int {
	for off := 0; ; {
		k := strings.Index(text[off:], name)
		if k < 0 {
			return -1
		}
		k += off
		end := k + len(name)
		if (k == 0 || !isIdentChar(text[k-1])) && (end == len(text) || !isIdentChar(text[end])) {
			return k
		}
		off = k + 1
	}
}

// namedAtColumn0 は text が列 0 の `word(` で始まるか（戻り値の型を前の行に置く GNU 流の
// 名前の行）。`STACK_OF(X) *word(` のように列 0 が別の名前の行は、その形ではない。
func namedAtColumn0(text, word string) bool {
	return strings.HasPrefix(text, word) && strings.HasPrefix(strings.TrimLeft(text[len(word):], " \t"), "(")
}

// LooksLikeParams は括弧の中 inner が関数の引数の並び（空、void、型と名前の組）に見えるか。
// `struct foo` だけ（STACK_OF(struct foo) の型の名前）は引数ではない。
func LooksLikeParams(inner string) bool {
	if inner == "" || inner == "void" {
		return true
	}
	if reTagOnly.MatchString(inner) {
		return false
	}
	return reParamDecl.MatchString(inner)
}

var reTagOnly = regexp.MustCompile(`^(?:const\s+)?(?:struct|union|enum)\s+[A-Za-z_]\w*$`)
