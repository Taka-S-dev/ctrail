package search

import "strings"

// 関数の名前は、構造体のタグ・メンバーの名前・引数の名前としても使われる（Linux の
// ext4_map_blocks は関数で、`struct ext4_map_blocks map;` のタグでもある。postgres の
// vacuum は関数で、`vacrel->worker_usage.vacuum` のメンバーで、`bool vacuum` の引数でもある）。
// 索引は名前でしか引かないので、そうした行が「呼び出し元」や「関数ポインタへの登録」に
// 混ざる。行の字面で、その名前が関数を指していない出現だけの行を見分ける。
//
// 呼び出し元を関数ごとに 1 件へ畳む前に掛けること。畳んでから外すと、先に来た
// `struct X map;` の行が代表になり、本物の呼び出しの行まで一緒に消える。

// tagWords は直後の名前を構造体・共用体・列挙のタグにする語。タグの名前空間は関数の名前と
// 別なので、`struct X` の X は関数 X ではない（宣言、引数、sizeof(struct X) のどれでも）。
var tagWords = map[string]bool{"struct": true, "union": true, "enum": true, "class": true}

// declStmtWords は「型の語 name」の形に見えても宣言にならない語。
var declStmtWords = map[string]bool{"return": true, "goto": true, "else": true, "case": true, "sizeof": true,
	"do": true, "break": true, "continue": true, "if": true, "while": true, "for": true, "switch": true,
	"typeof": true, "__typeof__": true, "alignof": true, "_Alignof": true}

// NotFunctionUse は、コードの行 line（コメント・文字列を落としたもの）の中の name の出現が
// どれも関数を指していないかを返す。関数を指さない出現は、構造体のタグ（`struct name`）、
// メンバーの名前（`->name` / `.name`）、fileScope のときの別物の宣言（`bool name,` の引数、
// `T name;` のメンバー）。name が無い行と前処理の行（`#define X name` はマクロ越しの使用）は
// false（判断しない）。
func NotFunctionUse(line, name string, fileScope bool) bool {
	if name == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
		return false
	}
	found := false
	for i := 0; ; {
		j := strings.Index(line[i:], name)
		if j < 0 {
			break
		}
		start := i + j
		end := start + len(name)
		i = start + 1
		if (start > 0 && isIdentByte(line[start-1])) || (end < len(line) && isIdentByte(line[end])) {
			continue // 語の一部
		}
		found = true
		before := strings.TrimRight(line[:start], " \t")
		after := strings.TrimLeft(line[end:], " \t")
		switch {
		case strings.HasSuffix(before, "->"), strings.HasSuffix(before, ".") && !strings.HasSuffix(before, "..."):
			// メンバーの名前。`.name = f` の指示付き初期化子も、name はメンバーの方
		case tagWords[trailingIdent(before)]:
			// 構造体のタグ。`struct name {` の定義も、`struct name *p` の引数も
		case fileScope && declaredAs(before, after):
		default:
			return false
		}
	}
	return found
}

// trailingIdent は s の末尾の識別子（無ければ空）。
func trailingIdent(s string) string {
	i := len(s)
	for i > 0 && isIdentByte(s[i-1]) {
		i--
	}
	return s[i:]
}

// declaredAs は「型の語 name」の形で、name が引数かメンバーとして宣言されているか。
// 直後が `(` なら関数の宣言・定義なので、ここでは宣言とみなさない。
func declaredAs(before, after string) bool {
	if after != "" && !strings.ContainsAny(after[:1], ",;)[:") {
		return false
	}
	w := trailingIdent(strings.TrimRight(strings.TrimRight(before, "*"), " \t"))
	if w == "" || declStmtWords[w] || (w[0] >= '0' && w[0] <= '9') {
		return false
	}
	return true
}
