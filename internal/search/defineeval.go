package search

import (
	"context"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// #define の置換部が整数定数式なら値を計算する（macro・enum・states の値）。
// (2|ERR_R_FATAL) のような定義はログの数値やビットフラグと突き合わせられない
// ので、人が余白で暗算している値をツールが出す。方針は enum の計算値と同じ
// 「間違った値を見せるくらいなら出さない」: 語彙の外（関数形式マクロ・
// sizeof・キャスト・比較・浮動小数）や定義の食い違いに当たった時点で諦める。
// 評価は自前の再帰下降パーサで行い、コードの実行は一切しない。

const (
	evalMaxDepth   = 6 // 識別子解決の入れ子上限（別名連鎖の4段より式の分は深めに）
	evalMaxLookups = 8 // 1 回の評価あたりの定義検索回数の上限。答えが遅くなりすぎない天井
)

// reDefineHead: #define 行の頭。group1=名前、group2=名前直後の '('（関数形式の印）。
// `#define A (x)` は置換部が括弧の別物なので、'(' は名前に密着したときだけ拾う。
var reDefineHead = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_]\w*)(\()?\s*(.*)$`)

// stripCommentsStateful は1行からコメントを除いたコードを返す。inComment は
// 行開始時点で /* ブロック内かどうか、戻り値は行終了時点の状態。
// 行単位の stripLineComment と違い複数行コメントをまたいで状態を持つ。
// 直前コメントに旧定義（コメントアウトされた #define）が残っているのは
// 実コードでよくある形で、状態なしで走査するとそちらを拾って誤値になる。
func stripCommentsStateful(line string, inComment bool) (string, bool) {
	var b strings.Builder
	i := 0
	for i < len(line) {
		if inComment {
			j := strings.Index(line[i:], "*/")
			if j < 0 {
				return b.String(), true
			}
			i += j + 2
			inComment = false
			continue
		}
		if strings.HasPrefix(line[i:], "/*") {
			inComment = true
			i += 2
			continue
		}
		if strings.HasPrefix(line[i:], "//") {
			break
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String(), inComment
}

// defineReplacement は #define の本文から name の置換部テキストを取り出す。
// 本文の先頭には直前コメントが付くことがあるので、コメント状態を追いながら
// 行単位で #define を探す。name の一致を要求するのは、索引の行ずれで別の
// マクロの行を掴んだとき誤った値を計算しないため。関数形式マクロは ok=false。
func defineReplacement(body, name string) (string, bool) {
	lines := strings.Split(body, "\n")
	inComment := false
	for i := 0; i < len(lines); i++ {
		code, still := stripCommentsStateful(lines[i], inComment)
		inComment = still
		m := reDefineHead.FindStringSubmatch(code)
		if m == nil || m[1] != name {
			continue
		}
		if m[2] == "(" {
			return "", false
		}
		expr := m[3]
		// 行末 \ の継続行を連結
		for strings.HasSuffix(strings.TrimRight(expr, " \t"), `\`) && i+1 < len(lines) {
			expr = strings.TrimSuffix(strings.TrimRight(expr, " \t"), `\`)
			i++
			cont, still := stripCommentsStateful(lines[i], inComment)
			inComment = still
			expr = strings.TrimRight(expr, " \t") + " " + strings.TrimLeft(cont, " \t")
		}
		// 式の途中で /* が閉じていない（コメントが次の物理行へ続く）場合、
		// 見えている部分だけ評価すると別の式の値になる
		if inComment {
			return "", false
		}
		expr = strings.TrimSpace(expr)
		if expr == "" {
			return "", false
		}
		return expr, true
	}
	return "", false
}

// evalTok は定数式の1トークン。kind: 'n'=数値 'i'=識別子 'o'=演算子 '('/')'
type evalTok struct {
	kind     byte
	op       string
	num      int64
	unsigned bool // リテラルの型が符号なし（u/U 接尾辞か、int に収まらない16進/8進）
	width    int  // リテラルの型の幅（32 か 64）
	name     string
}

// reCIntLiteral は C の整数リテラル字面（16進 or 10進/8進）。Go の ParseInt は
// 0b/0o/数字区切り _ も通してしまうので、C に無い字面を先に落とす。
var reCIntLiteral = regexp.MustCompile(`^(0[xX][0-9a-fA-F]+|[0-9]+)$`)

// literalType は整数リテラルの型（幅と符号）を C の規則で決める（int は 32 ビット、
// long と long long は 64 ビットとみなす）。接尾辞なしの10進は int → long、16進/8進は
// int → unsigned int → long の順で、値が収まる最初の型。u 付きは unsigned int →
// unsigned long。l / ll 付きは 64 ビット。
func literalType(n int64, decimal, u, l bool) (width int, unsigned bool) {
	switch {
	case u && l:
		return 64, true
	case l:
		return 64, false
	case u:
		if n <= math.MaxUint32 {
			return 32, true
		}
		return 64, true
	}
	if n <= math.MaxInt32 {
		return 32, false
	}
	if !decimal && n <= math.MaxUint32 {
		return 32, true
	}
	return 64, false
}

// lexConstExpr は式を字句に分ける。整数定数式の語彙（整数リテラル・識別子・
// ビット/算術演算子・括弧）の外の文字が現れたら ok=false。比較・論理演算・
// 三項・カンマは値こそ計算できるが #define 定数の用途では出ないので対象外。
func lexConstExpr(s string) ([]evalTok, bool) {
	var toks []evalTok
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c >= '0' && c <= '9':
			j := i
			for j < len(s) && (s[j] == '_' || s[j] >= '0' && s[j] <= '9' ||
				s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z') {
				j++
			}
			lit := s[i:j]
			k := len(lit)
			for k > 0 && strings.ContainsRune("uUlL", rune(lit[k-1])) {
				k--
			}
			if !reCIntLiteral.MatchString(lit[:k]) {
				return nil, false
			}
			// int64 に収まらない値（0xFFFFFFFFFFFFFFFF 等）は符号なし幅の解釈が
			// 要るので対象外。ビットを int64 に詰め替えると >> や / が誤値になる
			n, err := strconv.ParseInt(lit[:k], 0, 64)
			if err != nil {
				return nil, false
			}
			w, uns := literalType(n, !strings.HasPrefix(lit, "0"), strings.ContainsAny(lit[k:], "uU"), strings.ContainsAny(lit[k:], "lL"))
			toks = append(toks, evalTok{kind: 'n', num: n, unsigned: uns, width: w})
			i = j
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(s) && (s[j] == '_' || s[j] >= '0' && s[j] <= '9' ||
				s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z') {
				j++
			}
			toks = append(toks, evalTok{kind: 'i', name: s[i:j]})
			i = j
		case c == '(' || c == ')':
			toks = append(toks, evalTok{kind: c})
			i++
		case c == '<' || c == '>':
			if i+1 >= len(s) || s[i+1] != c {
				return nil, false // 単独の < > は比較
			}
			toks = append(toks, evalTok{kind: 'o', op: s[i : i+2]})
			i += 2
		case strings.ContainsRune("|&^+-*/%~", rune(c)):
			if (c == '|' || c == '&') && i+1 < len(s) && s[i+1] == c {
				return nil, false // || と && は論理演算
			}
			toks = append(toks, evalTok{kind: 'o', op: string(c)})
			i++
		default:
			return nil, false
		}
	}
	if len(toks) == 0 {
		return nil, false
	}
	// 識別子直後の '(' は関数形式マクロの呼び出し（sizeof(x) もここで落ちる）
	for k := 0; k+1 < len(toks); k++ {
		if toks[k].kind == 'i' && toks[k+1].kind == '(' {
			return nil, false
		}
	}
	return toks, true
}

// evalVal は評価中の値と、その C の型（幅と符号）。int は 32 ビット、long は 64 ビット
// とみなし、演算は C と同じく型の幅で行う（`1 << 31` は int のあふれ、`0xFFFFFFFFu + 1`
// は 0）。符号付きのあふれのような未定義の動作は、値を出さずに拒む。
//
// width 0 の符号なしは、幅の分からない型（typedef へのキャスト）を通った値。
// 幅で答えが変わる演算（~ / 単項 - / 負になる結果）は拒む。
type evalVal struct {
	n        int64
	unsigned bool
	width    int
}

// wrap は符号なしで幅の分かる値を、その幅に切る。
func (v evalVal) wrap() evalVal {
	if v.unsigned && v.width > 0 && v.width < 64 {
		v.n &= int64(1)<<uint(v.width) - 1
	}
	return v
}

// evalState は1回の注釈処理で共有する解決コンテキスト。
// cache は同じ識別子の再解決を防ぎ、seen は循環定義を検出する。
type evalState struct {
	resolve func(string) (string, bool)
	cache   map[string]evalVal
	seen    map[string]bool
	depth   int
	// isType は名前が型か（組み込みの整数型か typedef）。`((Size) 0x3fffffff)` のような
	// 整数の型へのキャストを読み飛ばすのに使う。nil ならキャストは読まない
	isType func(string) bool
}

type evalParser struct {
	toks []evalTok
	pos  int
	st   *evalState
}

// evalDefineExpr は expr を C の整数定数式として評価する。resolve は識別子を
// 一意な #define 置換部へ引く関数（見つからない・一意でないときは ok=false）。
func evalDefineExpr(expr string, resolve func(string) (string, bool)) (int64, bool) {
	st := &evalState{resolve: resolve, cache: map[string]evalVal{}, seen: map[string]bool{}}
	v, ok := st.eval(expr)
	return v.n, ok
}

func (st *evalState) eval(expr string) (evalVal, bool) {
	toks, ok := lexConstExpr(expr)
	if !ok {
		return evalVal{}, false
	}
	p := &evalParser{toks: toks, st: st}
	v, ok := p.parseBinary(1)
	if !ok || p.pos != len(p.toks) {
		return evalVal{}, false
	}
	return v, true
}

// 2項演算の優先順位（C準拠、値が大きいほど強い）。全て左結合。
var evalPrec = map[string]int{
	"|": 1, "^": 2, "&": 3,
	"<<": 4, ">>": 4,
	"+": 5, "-": 5,
	"*": 6, "/": 6, "%": 6,
}

func (p *evalParser) parseBinary(minPrec int) (evalVal, bool) {
	left, ok := p.parseUnary()
	if !ok {
		return evalVal{}, false
	}
	for p.pos < len(p.toks) {
		t := p.toks[p.pos]
		if t.kind != 'o' {
			break
		}
		prec, isBin := evalPrec[t.op]
		if !isBin || prec < minPrec {
			break
		}
		p.pos++
		right, ok := p.parseBinary(prec + 1)
		if !ok {
			return evalVal{}, false
		}
		r, ok := binaryOp(t.op, left, right)
		if !ok {
			return evalVal{}, false
		}
		left = r
	}
	return left, true
}

// commonType は2項演算（シフト以外）の結果の型を、C の通常の算術変換で決める。
// 両辺は int 以上に格上げ済み。幅が同じなら符号なしが勝ち、違えば広い方の型になる
// （64 ビットの符号付きは 32 ビットの符号なしの値を全部表せる）。
func commonType(a, b evalVal) (width int, unsigned bool) {
	if (a.unsigned && a.width == 0) || (b.unsigned && b.width == 0) {
		return 0, true
	}
	switch {
	case a.width == b.width:
		return a.width, a.unsigned || b.unsigned
	case a.width > b.width:
		return a.width, a.unsigned
	default:
		return b.width, b.unsigned
	}
}

// fitType は正確な値 x を型（width, unsigned）の値にする。符号なしは幅で切る
// （C で決まった動作）。符号付きで収まらないのはあふれ（未定義）なので ok=false。
// int64 に入らない値（64 ビットの符号なしの上半分、幅の分からない型の大きな値）も拒む。
func fitType(x *big.Int, width int, unsigned bool) (evalVal, bool) {
	if !unsigned && width == 0 {
		width = 64 // 符号付きは常に幅を持つが、念のため一番広い型で見る
	}
	v := new(big.Int).Set(x)
	if unsigned && width > 0 {
		mod := new(big.Int).Lsh(big.NewInt(1), uint(width))
		v.Mod(v, mod) // Mod は負でない余りを返す
	}
	if unsigned && v.Sign() < 0 {
		return evalVal{}, false
	}
	if !unsigned {
		lim := new(big.Int).Lsh(big.NewInt(1), uint(width-1))
		if v.Cmp(lim) >= 0 || v.Cmp(new(big.Int).Neg(lim)) < 0 {
			return evalVal{}, false
		}
	}
	if !v.IsInt64() {
		return evalVal{}, false
	}
	return evalVal{n: v.Int64(), unsigned: unsigned, width: width}, true
}

// binaryOp は2項演算を C の型の規則で計算する。
func binaryOp(op string, left, right evalVal) (evalVal, bool) {
	l, r := big.NewInt(left.n), big.NewInt(right.n)
	if op == "<<" || op == ">>" {
		// 結果は左辺の型。負や幅以上のシフト量は未定義
		w := left.width
		if w == 0 {
			w = 64
		}
		if right.n < 0 || right.n >= int64(w) {
			return evalVal{}, false
		}
		if left.n < 0 {
			// 負値の << は未定義、>> は処理系依存
			return evalVal{}, false
		}
		x := new(big.Int)
		if op == "<<" {
			x.Lsh(l, uint(right.n))
		} else {
			x.Rsh(l, uint(right.n))
		}
		return fitType(x, left.width, left.unsigned)
	}
	w, uns := commonType(left, right)
	// 両辺を結果の型に変換する（符号なしへは幅で切る。`-1 / 2u` の -1 は 4294967295）
	lc, ok := fitType(l, w, uns)
	if !ok {
		return evalVal{}, false
	}
	rc, ok := fitType(r, w, uns)
	if !ok {
		return evalVal{}, false
	}
	l, r = big.NewInt(lc.n), big.NewInt(rc.n)
	x := new(big.Int)
	switch op {
	case "|":
		x.Or(l, r)
	case "^":
		x.Xor(l, r)
	case "&":
		x.And(l, r)
	case "+":
		x.Add(l, r)
	case "-":
		x.Sub(l, r)
	case "*":
		x.Mul(l, r)
	case "/", "%":
		if r.Sign() == 0 {
			return evalVal{}, false
		}
		// Quo / Rem はゼロ方向切り捨てで C と同じ
		if op == "/" {
			x.Quo(l, r)
		} else {
			x.Rem(l, r)
		}
	default:
		return evalVal{}, false
	}
	return fitType(x, w, uns)
}

func (p *evalParser) parseUnary() (evalVal, bool) {
	if p.pos < len(p.toks) && p.toks[p.pos].kind == 'o' {
		op := p.toks[p.pos].op
		if op == "~" || op == "-" || op == "+" {
			p.pos++
			v, ok := p.parseUnary()
			if !ok {
				return evalVal{}, false
			}
			// 幅の分からない符号なしの ~ や - は、幅で答えが変わるので拒む。幅が分かれば
			// その型の幅で計算する（~0U は 4294967295、-1U も同じ。INT_MIN の - はあふれ）
			if op == "+" {
				return v, true
			}
			if v.unsigned && v.width == 0 {
				return evalVal{}, false
			}
			x := big.NewInt(v.n)
			if op == "~" {
				x.Not(x)
			} else {
				x.Neg(x)
			}
			return fitType(x, v.width, v.unsigned)
		}
	}
	return p.parsePrimary()
}

func (p *evalParser) parsePrimary() (evalVal, bool) {
	if p.pos >= len(p.toks) {
		return evalVal{}, false
	}
	t := p.toks[p.pos]
	switch t.kind {
	case 'n':
		p.pos++
		return evalVal{n: t.num, unsigned: t.unsigned, width: t.width}, true
	case 'i':
		p.pos++
		return p.st.resolveIdent(t.name)
	case '(':
		// 整数の型へのキャスト `(Size) x`、`(unsigned long) x`: 括弧の中が型の名前だけで、
		// 後ろに値が続く。ポインタへのキャスト（* を含む）は整数にならないので読まない
		if p.st.isType != nil {
			j := p.pos + 1
			allTypes := j < len(p.toks) && p.toks[j].kind == 'i'
			for ; j < len(p.toks) && p.toks[j].kind == 'i'; j++ {
				if !p.st.isType(p.toks[j].name) {
					allTypes = false
				}
			}
			if allTypes && j+1 < len(p.toks) && p.toks[j].kind == ')' {
				nx := p.toks[j+1]
				if nx.kind == 'n' || nx.kind == 'i' || nx.kind == '(' || (nx.kind == 'o' && (nx.op == "~" || nx.op == "-" || nx.op == "+")) {
					var names []string
					for k := p.pos + 1; k < j; k++ {
						names = append(names, p.toks[k].name)
					}
					p.pos = j + 1
					v, ok := p.parseUnary()
					if !ok {
						return v, false
					}
					return castTo(names, v)
				}
			}
		}
		p.pos++
		v, ok := p.parseBinary(1)
		if !ok || p.pos >= len(p.toks) || p.toks[p.pos].kind != ')' {
			return evalVal{}, false
		}
		p.pos++
		return v, true
	}
	return evalVal{}, false
}

func (st *evalState) resolveIdent(name string) (evalVal, bool) {
	if v, ok := st.cache[name]; ok {
		return v, true
	}
	if st.seen[name] || st.depth >= evalMaxDepth {
		return evalVal{}, false
	}
	expr, ok := st.resolve(name)
	if !ok {
		return evalVal{}, false
	}
	st.seen[name] = true
	st.depth++
	v, ok := st.eval(expr)
	st.depth--
	delete(st.seen, name)
	if !ok {
		return evalVal{}, false
	}
	st.cache[name] = v
	return v, true
}

// newDefineResolver は識別子 → 一意な #define 置換部の解決関数を作る
// （macro の値、enum の値、states の値の計算で共有）。
// 解決は別名連鎖と同じ優先順位（gtags → rg）。同名 #define が複数あり
// 置換部が食い違う場合（ifdef 分岐など）はどれが生きているか分からないので
// 解決しない。読めなかった定義も「食い違っているかもしれない定義」なので
// 黙って飛ばさず失敗にする。
func newDefineResolver(ctx context.Context, dir, glob string, maxLookups int) func(string) (string, bool) {
	return newDefineResolverP(ctx, dir, glob, maxLookups, nil)
}

// newDefineResolverP は newDefineResolver と同じだが、ビルドの設定 p（nil 可）で切れて
// いる #define を候補から外す（#ifndef __KERNEL__ の中の別の定義で値が決まらない、を防ぐ）。
func newDefineResolverP(ctx context.Context, dir, glob string, maxLookups int, p *Profile) func(string) (string, bool) {
	lookups := 0
	type defEntry struct {
		expr string
		ok   bool
	}
	defCache := map[string]defEntry{}
	return func(name string) (string, bool) {
		if c, hit := defCache[name]; hit {
			return c.expr, c.ok
		}
		if lookups >= maxLookups || ctx.Err() != nil {
			return "", false
		}
		lookups++
		var dh []DefHit
		if GtagsAvailable(dir) {
			dh, _ = GtagsFindDefinitions(ctx, name, dir)
		}
		if len(dh) == 0 {
			dh, _ = FindDefinitionsN(ctx, name, dir, glob, 5)
		}
		uniq := ""
		found := true
		var expr string
		for _, h := range dh {
			// define と enum メンバだけが候補。他の kind（同名の変数等）は
			// 値の根拠にならないが、候補を妨げもしないので飛ばす
			if h.Kind != "define" && h.Kind != "enum_member" {
				continue
			}
			if !p.Empty() {
				if le, err := p.EvalLine(h.File, h.Line); err == nil && le.State == TriFalse {
					continue
				}
			}
			lines, err := CachedLines(h.File)
			if err != nil {
				found = false
				break
			}
			var e string
			if h.Kind == "define" {
				body := extractDefineBlock(lines, h.Line)
				if body == "" {
					body = h.Text
				}
				var ok bool
				e, ok = defineReplacement(body, name)
				if !ok {
					found = false
					break
				}
			} else {
				e = resolveEnumMember(lines, h, name)
				if e == "" {
					found = false
					break
				}
			}
			norm := strings.Join(strings.Fields(e), " ")
			if uniq != "" && norm != uniq {
				found = false
				break
			}
			uniq, expr = norm, e
		}
		if uniq == "" || !found {
			defCache[name] = defEntry{}
			return "", false
		}
		defCache[name] = defEntry{expr: expr, ok: true}
		return expr, true
	}
}

// resolveEnumMember は enum メンバの hit から値の10進文字列を返す（"" = 失敗）。
// 索引の行ずれは HealLine で追従し、行が本当にそのメンバか名前で確認する —
// ずれたまま数えると別のメンバの値になる。値の計算は enumMemberValue
// （解釈できない enum は諦める側に倒れる）。
func resolveEnumMember(lines []string, h DefHit, name string) string {
	to := HealLine(h.File, h.Line, h.Text)
	if to < 1 || to > len(lines) {
		return ""
	}
	t := strings.TrimSpace(stripLineComment(lines[to-1]))
	m := reEnumValueLine.FindStringSubmatch(t)
	if m == nil || m[1] != name {
		return ""
	}
	v, ok := enumMemberValue(lines, to)
	if !ok {
		return ""
	}
	return strconv.FormatInt(v, 10)
}

// EvalMacroValues は names の各マクロを整数値まで評価して返す（macro の答え）。
// ERR_R_FATAL のような識別子入りの式も別名を辿って計算する。値が決まらない
// 名前（未定義・多重定義の食い違い・関数形式・非定数）は結果に含めない。
// 検索回数の上限は名前数に比例させる（1個の解決に別名連鎖が数段入りうる）。
// 途中で解決した中間の名前（(2|ERR_R_FATAL) の ERR_R_FATAL 等）も返す —
// 結論の値だけでは導出過程を検証できない。
func EvalMacroValues(ctx context.Context, names []string, dir, glob string) map[string]string {
	return EvalMacroValuesProfile(ctx, names, dir, glob, nil)
}

// EvalMacroValuesProfile は EvalMacroValues と同じだが、ビルドの設定 p（nil 可）が値を
// 与える名前はその値を使い、定義されないとする名前は値なしにする（--define BLCKSZ=8192）。
func EvalMacroValuesProfile(ctx context.Context, names []string, dir, glob string, p *Profile) map[string]string {
	out := map[string]string{}
	st := &evalState{
		resolve: p.Resolver(newDefineResolverP(ctx, dir, glob, 4*len(names)+evalMaxLookups, p)),
		cache:   map[string]evalVal{},
		seen:    map[string]bool{},
		isType:  macroCastTypes(dir),
	}
	for _, n := range names {
		st.eval(n)
	}
	// 要求された名前も中間の名前も、成功したものは全て cache に載っている
	for name, v := range st.cache {
		out[name] = strconv.FormatInt(v.n, 10)
	}
	return out
}

// castTypeWords は整数の型の名前（キャストを読み飛ばしてよいもの）。
var castTypeWords = map[string]bool{
	"int": true, "long": true, "short": true, "char": true, "unsigned": true, "signed": true,
	"size_t": true, "ssize_t": true, "uintptr_t": true, "intptr_t": true, "ptrdiff_t": true, "off_t": true,
	"int8_t": true, "int16_t": true, "int32_t": true, "int64_t": true,
	"uint8_t": true, "uint16_t": true, "uint32_t": true, "uint64_t": true,
	"u8": true, "u16": true, "u32": true, "u64": true, "s8": true, "s16": true, "s32": true, "s64": true,
	"__u8": true, "__u16": true, "__u32": true, "__u64": true, "__s32": true, "__s64": true,
	"BYTE": true, "WORD": true, "DWORD": true, "UINT": true, "ULONG": true, "LONG": true, "BOOL": true,
}

// macroCastTypes は、組み込みの整数型と、索引の typedef をキャストの型とみなす判定を返す。
func macroCastTypes(dir string) func(string) bool {
	syms := typeSymbols(dir)
	return func(name string) bool {
		if castTypeWords[name] {
			return true
		}
		_, ok := syms.Typedefs[name]
		return ok
	}
}

// castWidths は幅の分かる整数の型（ビット数）。符号なしの型は値をその幅で切る。
var castWidths = map[string]int{
	"char": 8, "u8": 8, "s8": 8, "uint8_t": 8, "int8_t": 8, "uchar": 8, "__u8": 8, "__s8": 8,
	"short": 16, "u16": 16, "s16": 16, "uint16_t": 16, "int16_t": 16, "__u16": 16, "__s16": 16, "__le16": 16, "__be16": 16,
	"int": 32, "u32": 32, "s32": 32, "uint32_t": 32, "int32_t": 32, "__u32": 32, "__s32": 32, "__le32": 32, "__be32": 32, "uint": 32,
	"uint8": 8, "int8": 8, "uint16": 16, "int16": 16, "uint32": 32, "int32": 32, "uint64": 64, "int64": 64,
	"u64": 64, "s64": 64, "uint64_t": 64, "int64_t": 64, "__u64": 64, "__s64": 64, "__le64": 64, "__be64": 64,
}

// castTo は値 v を型 names（`unsigned long`、`uint32_t`、`Size`）へのキャストとして読む。
// 幅の分かる符号なしの型なら、その幅で切る（`(uint32_t)-1` は 4294967295、`(u8)0x1ff` は
// 255）。符号付きの型は、幅に収まる値だけを受ける。幅の分からない型（typedef）は、どの
// 整数の型にも収まる小さな負でない値だけを受け、後ろの ~ や - は拒む（幅で答えが変わる）。
func castTo(names []string, v evalVal) (evalVal, bool) {
	// 幅は大きさの語（char・short・long）か幅の分かる typedef（u8、uint32_t）で決まり、
	// int と unsigned だけなら 32。unsigned は符号の印で、幅は変えない（unsigned char は 8）
	width, unsigned, known, sawInt := 0, false, true, false
	for _, n := range names {
		switch n {
		case "unsigned":
			unsigned, sawInt = true, true
		case "signed", "int":
			sawInt = true
		case "const", "volatile":
		case "char":
			width = 8
		case "short":
			width = 16
		case "long":
			width = 64
		default:
			if w, ok := castWidths[n]; ok {
				width = w
				if strings.HasPrefix(n, "u") || strings.HasPrefix(n, "__u") || strings.HasPrefix(n, "__le") || strings.HasPrefix(n, "__be") {
					unsigned = true
				}
			} else {
				known = false // typedef（size_t、Size、Oid、dma_addr_t など）
			}
		}
	}
	if width == 0 && sawInt && known {
		width = 32
	}
	if !known || width == 0 {
		// 幅の分からない型（typedef）: 負の値は型の幅と符号で答えが変わるので拒む。
		// 後ろの ~ や - も、符号なしの印で拒まれる
		if v.n < 0 {
			return evalVal{}, false
		}
		v.unsigned, v.width = true, 0
		return v, true
	}
	if unsigned {
		if width >= 64 && v.n < 0 {
			return evalVal{}, false // 64 ビットの符号なしの大きな値は int64 で表せない
		}
		v.unsigned, v.width = true, width
		v = v.wrap()
		if width < 32 {
			// int より狭い型は、式の中で int に格上げされる（~(u8)0 は -1、(u8)200 + (u8)100 は 300）
			v.unsigned, v.width = false, 32
		} else if width > 64 {
			v.width = 64
		}
		return v, true
	}
	// 符号付きの型: 幅に収まる値だけを受ける（収まらない値の変換は処理系で決まる）。中の
	// 符号なしの印は外す（`(int)(u8)5` は int）
	if width < 64 {
		lim := int64(1) << uint(width-1)
		if v.n < -lim || v.n >= lim {
			return evalVal{}, false
		}
	}
	// int より狭い型は int に格上げされる
	v.unsigned, v.width = false, 32
	if width > 32 {
		v.width = 64
	}
	return v, true
}
