package search

import (
	"regexp"
	"sort"
	"strings"
)

// MarkAssignments は参照のうち「その語へ書き込んでいる行」に印を付ける。
//
// 「この変数を誰が書き換えているか」はデバッグで最も多い問いだが、参照一覧では
// 読み出しに埋もれる。`s->state` の参照が 200 件あっても、知りたいのは代入して
// いる数件だけ、ということが起きる。
//
// 判定するのは行の字面だけで、値の流れは追わない。どの値が入るか・どこから
// 来たかを推定すると、条件分岐や fall-through の解釈を誤ったときに黙って
// 嘘をつく。ここでは「書いている行かどうか」しか答えない。
func MarkAssignments(sites []CallSite, word string) {
	markAssignmentsWith(sites, word, nil)
}

// markAssignmentsWith は MarkAssignments に、引数へ書き込む呼び出しの判定（w）を足したもの。
// WRITE_ONCE(s->x, v) や ItemPointerSet(&t->x, ...) のような、呼び出しを通した書き込みも印を付ける。
func markAssignmentsWith(sites []CallSite, word string, w *Writers) {
	re := assignMatcher(word)

	// 判定はコメント・文字列を落とした行で行う。生の行を見ると
	// `TEST_info("nid = %s", ...)` の書式文字列が代入に見える
	code := codeOnlyCache{}
	for i := range sites {
		text := sites[i].Text
		if lines, err := CachedLines(sites[i].File); err == nil {
			c := code.get(sites[i].File, lines)
			if n := sites[i].CallLine; n >= 1 && n <= len(c) {
				text = c[n-1]
			}
		}
		sites[i].Assign, _ = w.lineWrites(text, word, re)
	}
}

// assignMatcher は「その語へ書き込む行か」を判定する検査器を1つ組む。
// 語ごとに1回だけ組めるよう切り出してある（1行ずつ判定する呼び出し側が、
// 行の数だけ正規表現を組み直さずに済む）。
//
// 名前が構造体メンバか同名のローカルかは、その行だけでは決まらない。
// 「ファイル内にメンバ形が一度でも出たら裸の代入を無視する」という規則を
// 置いていたが、`curves[n].nid` が1行あるだけで同じファイルのローカル
// `nid = NID_...` が全部消えた（openssl の ecparam.c で30件）。
// ファイル全体を見て決めるのは推論であり、外したときに黙って取りこぼす。
// どちらの名前への書き込みも出し、区別は行の字面を見た人に任せる。
func assignMatcher(word string) *regexp.Regexp {
	return assignRe(regexp.QuoteMeta(word), `(?:(?:->|\.)\s*)?`)
}

// assignRe は「その語へ書き込む」形にマッチする正規表現を組む。
// 単純代入・複合代入・前後の ++ / -- を見る。`==` や `<=` は等値比較なので外す
// （`=` の直前が語か空白のときしか通らないので、`!=` `<=` `>=` は自然に外れる）。
func assignRe(quotedWord, prefix string) *regexp.Regexp {
	w := prefix + `\b` + quotedWord + `\b`
	return regexp.MustCompile(strings.Join([]string{
		w + `\s*(?:\+|-|\*|/|%|&|\||\^|<<|>>)?=(?:[^=]|$)`, // x = / x += ...
		w + `\s*(?:\+\+|--)`, // x++ / x--
		// `++x` は x への書き込みだが、`++p->n` が増やすのは n なので、
		// 語のあとにメンバ参照や添字が続く形は除く
		`(?:\+\+|--)\s*` + w + `(?:[^A-Za-z0-9_.\[-]|$)`, // ++x / --x
	}, "|"))
}

// WrittenAt は text の中で word へ書き込んでいる出現の、語の先頭の位置を返す。
// `len = skb->len` で書き込まれているのは左の len で、右の skb->len は読み出し。
// 「どの struct のメンバーへの書き込みか」は、この位置の語の受け手で決める。
// 書き込むと分かっている呼び出しに渡している出現（WRITE_ONCE(s->len, v)）も含む。
// w は nil でもよい（組み込みの表だけで判定する）。
func WrittenAt(text, word string, w *Writers) []int {
	reWord := regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`)
	var out []int
	for _, m := range assignMatcher(word).FindAllStringIndex(text, -1) {
		if l := reWord.FindStringIndex(text[m[0]:m[1]]); l != nil {
			out = append(out, m[0]+l[0])
		}
	}
	for _, cw := range w.CallWritesIn(text, word) {
		if cw.Sure && !containsInt(out, cw.Pos) {
			out = append(out, cw.Pos)
		}
	}
	sort.Ints(out)
	return out
}

// MayWriteAt は text の中で word を「書くかもしれない」形で渡している出現の位置を返す
// （アドレスを本体の分からない関数へ渡す、メンバーの名前を offsetof やマクロへ渡す）。
// 書き込むと分かっている出現は WrittenAt の側で、ここには入れない。
func MayWriteAt(text, word string, w *Writers) []int {
	var out []int
	for _, cw := range w.CallWritesIn(text, word) {
		if cw.May && !cw.Sure {
			out = append(out, cw.Pos)
		}
	}
	return out
}

// LineWrites は 1 行（コメント・文字列を落としたもの）が word へ書き込む（sure）か、
// 書くかもしれないだけ（may）かを返す。
func LineWrites(text, word string, w *Writers) (sure, may bool) {
	return w.lineWrites(text, word, assignMatcher(word))
}

func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// 読み出しの判定（`refs NAME --read`）。上の書き込みの判定の裏返しで、行の字面だけを見る。
//
// 出現ごとに、次のどれか（複数）を持つ:
//   - 書き込み: `x = v`（単純代入）
//   - 読み書き: `x += v`、`x++`、`--x`（今の値を読んでから書くので両方）
//   - 書き込み（呼び出し）: `WRITE_ONCE(x, v)`、`memset(&x, 0, n)`（書き込むと分かっている呼び出し。
//     atomic_inc(&x) のように今の値も読むものは読み書き）
//   - アドレス: `&x`、`&s->x`（値は読まないが、渡した先で読み書きされうる）。メンバーの名前を
//     offsetof やマクロへ渡しているものも、位置を取っているのでこれに入れる
//   - 読み出し: それ以外すべて（`x[i] = v`、`x->f = v` も x を読んでその先へ書くので読み出し）
//
// 「読む行」は読み出し・読み書き・アドレスのどれかがある行。アドレスを外すと
// `memcpy(&dst, &x, n)` のような読み出しを黙って取りこぼすので、残して印を付ける。

// Access は word の 1 つの出現の使われ方。
type Access struct {
	Pos   int  // text の中の語の先頭
	Read  bool // 今の値を読む
	Write bool // 値を書き換える
	Addr  bool // アドレスを取る（&x）
	// Member は語の前に -> か . があること（struct のメンバーとしての出現）
	Member bool
	// Via は呼び出しを通した書き込みのときの、呼んでいる名前（WRITE_ONCE）
	Via string
	// MayWrite はアドレス（位置）を本体の分からない呼び出しへ渡していること
	MayWrite bool
}

// Accesses は text の中の word の出現それぞれの使われ方を返す。w は nil でもよい。
func Accesses(text, word string, w *Writers) []Access {
	reWord := regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`)
	writes := map[int]bool{} // 語の位置 → 単純代入か
	for _, m := range assignMatcher(word).FindAllStringIndex(text, -1) {
		l := reWord.FindStringIndex(text[m[0]:m[1]])
		if l == nil {
			continue
		}
		pos := m[0] + l[0]
		rest := strings.TrimLeft(text[pos+len(word):], " \t")
		writes[pos] = strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==")
	}
	calls := map[int]CallWrite{}
	if strings.Contains(text, "(") {
		for _, cw := range w.CallWritesIn(text, word) {
			calls[cw.Pos] = cw
		}
	}
	var out []Access
	for _, l := range reWord.FindAllStringIndex(text, -1) {
		before := strings.TrimRight(text[:l[0]], " \t")
		a := Access{Pos: l[0], Member: strings.HasSuffix(before, "->") || strings.HasSuffix(before, ".")}
		cw, call := calls[l[0]]
		if plain, ok := writes[l[0]]; ok {
			a.Write = true
			a.Read = !plain // 複合代入と ++ / -- は今の値を読む
		} else if call && cw.Sure {
			a.Write, a.Read, a.Via = true, cw.ReadToo, cw.Callee
		} else if addressTaken(text, l[0]) {
			a.Addr = true
			a.MayWrite = call && cw.May
		} else if call && cw.May {
			// メンバーの名前を offsetof やマクロへ渡している: 位置を取っている
			a.Addr, a.MayWrite = true, true
		} else {
			a.Read = true
		}
		out = append(out, a)
	}
	return out
}

// ReadAt は text の中で word を読んでいる出現（読み出し・読み書き・アドレス）の、
// 語の先頭の位置を返す。WrittenAt の裏返し。
func ReadAt(text, word string, w *Writers) []int {
	var out []int
	for _, a := range Accesses(text, word, w) {
		if a.Read || a.Addr {
			out = append(out, a.Pos)
		}
	}
	return out
}

// AccessLabel は出現の並び（Accesses の結果）の使われ方をまとめて、"read" / "write" /
// "addr" のカンマ区切りで返す（`x++` は "read,write"）。
func AccessLabel(accesses []Access) string {
	var read, write, addr bool
	for _, a := range accesses {
		read = read || a.Read
		write = write || a.Write
		addr = addr || a.Addr
	}
	var parts []string
	if read {
		parts = append(parts, "read")
	}
	if write {
		parts = append(parts, "write")
	}
	if addr {
		parts = append(parts, "addr")
	}
	return strings.Join(parts, ",")
}

// reRecvTail は語の直前の受け手の式（`s->`、`a.b[i].`、`(*p)->`）。アドレスの & は
// その前に付く（`&s->x` は x のアドレス）。
var reRecvTail = regexp.MustCompile(`(?:(?:[A-Za-z_]\w*|\(\s*\*\s*[A-Za-z_]\w*\s*\))(?:\s*\[[^\]]*\])*\s*(?:->|\.)\s*)+$`)

// reCastTail は `(char *)`、`(const void *)`、`(struct x *)` のような型へのキャストで
// 終わる式。そのあとの & は単項（アドレス）で、`(n) & mask` のような 2 項の & と分ける。
var reCastTail = regexp.MustCompile(`\(\s*(?:const\s+|volatile\s+|struct\s+|union\s+|unsigned\s+|signed\s+)*[A-Za-z_]\w*(?:\s+[A-Za-z_]\w*)*\s*\*+\s*\)\s*$`)

// unaryKeywords は、そのあとの & が単項になる語。
var unaryKeywords = map[string]bool{"return": true, "sizeof": true, "case": true}

// addressTaken は text の pos にある語の前に、アドレスを取る単項の & があるかを返す。
// `a & x`（ビットの積）と `a && x` は外す。
func addressTaken(text string, pos int) bool {
	before := strings.TrimRight(text[:pos], " \t")
	if strings.HasSuffix(before, "->") || strings.HasSuffix(before, ".") {
		loc := reRecvTail.FindStringIndex(before)
		if loc == nil {
			// 受け手が読めない（呼び出しの戻り値など）。& は見ない
			return false
		}
		before = strings.TrimRight(before[:loc[0]], " \t")
	}
	// `&(x)` / `&(s->x)`
	for strings.HasSuffix(before, "(") {
		before = strings.TrimRight(strings.TrimSuffix(before, "("), " \t")
		if strings.HasSuffix(before, "&") {
			break
		}
	}
	if !strings.HasSuffix(before, "&") || strings.HasSuffix(before, "&&") {
		return false
	}
	prev := strings.TrimRight(strings.TrimSuffix(before, "&"), " \t")
	if prev == "" {
		return true
	}
	if reCastTail.MatchString(prev) {
		return true
	}
	c := prev[len(prev)-1]
	if c == ')' || c == ']' || isIdentChar(c) {
		// 直前が値（識別子・閉じ括弧）なら 2 項の &。ただし return / sizeof のあとは単項
		i := len(prev)
		for i > 0 && isIdentChar(prev[i-1]) {
			i--
		}
		return unaryKeywords[prev[i:]]
	}
	return true
}

// readsLine は 1 行が word を読んでいるか（ReadAt が空でないか）。呼び出しの引数でない
// 出現が 1 つでも読み出しかアドレスなら、呼び出し先の定義を引かずに答える
// （--read の絞り込みは索引の全件に掛かるので、引く回数を減らす）。
func readsLine(text, word string, w *Writers) bool {
	writes := map[int]bool{}
	reWord := regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`)
	for _, m := range assignMatcher(word).FindAllStringIndex(text, -1) {
		if l := reWord.FindStringIndex(text[m[0]:m[1]]); l != nil {
			writes[m[0]+l[0]] = true
		}
	}
	for _, p := range wordPositions(text, word) {
		if writes[p] {
			continue
		}
		ac, ok := argContext(text, p, len(word))
		if !ok {
			return true
		}
		if _, builtin := builtinWriteRule(ac.callee); ac.addr && !builtin {
			// アドレスを渡している。書き込むだけの呼び出しかは定義を読まないと分からないので、
			// ここでは残す（一覧の側で行の使われ方を付け、書き込むだけの行は落とす）
			return true
		}
	}
	return len(ReadAt(text, word, w)) > 0
}
