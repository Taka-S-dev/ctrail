package engine

import (
	"context"
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 関数が関数ポインタの表に入っていると、呼び出し元は「表の名前を使う所」ではなく
// 「その表のメンバーを通して呼ぶ所」（`o->read(...)`、`ops.read(...)`）になる。
// 表の中で関数が入っている位置からメンバー名と構造体の型を決め、その型のメンバーを
// 呼んでいる所を集める。受け手の式の型が辿れたものだけを、その型として数える。

// Slot は関数が入っている、構造体の型とメンバー。
type Slot struct {
	Struct string `json:"struct"`
	Member string `json:"member"`
}

var reAttrName = regexp.MustCompile(`\b__\w+\b`)

// stripAttrs は宣言から `__` で始まる属性（`__read_mostly`、`__initdata`、
// `__attribute__((aligned(8)))`、`__section(".x")`）を、後ろの括弧ごと取り除く。括弧は
// 入れ子を数えて閉じる所まで（正規表現では入れ子の括弧の終わりが決まらない）。
func stripAttrs(decl string) string {
	var b strings.Builder
	rest := decl
	for {
		loc := reAttrName.FindStringIndex(rest)
		if loc == nil {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:loc[0]])
		b.WriteByte(' ')
		rest = rest[loc[1]:]
		t := strings.TrimLeft(rest, " \t")
		if strings.HasPrefix(t, "(") {
			depth := 0
			for i := 0; i < len(t); i++ {
				if t[i] == '(' {
					depth++
				} else if t[i] == ')' {
					depth--
					if depth == 0 {
						rest = t[i+1:]
						break
					}
				}
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// tableType は file の declLine 行から始まる表の宣言の型（struct の名前）を返す。
// マクロで宣言した表（`DEFINE_SCHED_CLASS(fair) = {`）は、マクロを展開して読む。
func (e *Engine) tableType(absFile string, declLine int) string {
	owner, _ := e.tableDecl(absFile, declLine)
	return owner
}

// tableSlot は、表（declLine 行から始まる初期化子）の callLine 行にある fn が、
// どの型のどのメンバーに入っているかを返す。`.m = fn` と、位置で並べた要素を読む。
func (e *Engine) tableSlot(absFile string, declLine, callLine int, fn string) (Slot, bool) {
	lines, err := e.tableLines(absFile)
	if err != nil || callLine < 1 || callLine > len(lines) {
		return Slot{}, false
	}
	owner := e.tableType(absFile, declLine)
	if owner == "" {
		// 型をマクロで書いた表でも、メンバーの名前を持つ struct が 1 つなら決まる
		return e.uniqueMemberSlot(lines[callLine-1], fn)
	}
	reDesig := regexp.MustCompile(`\.\s*([A-Za-z_]\w*)\s*=\s*(?:\([^()]*\)\s*)?&?\s*` + regexp.QuoteMeta(fn) + `\b`)
	if m := reDesig.FindStringSubmatch(lines[callLine-1]); m != nil {
		return Slot{Struct: e.memberHolder(owner, m[1]), Member: m[1]}, true
	}
	order, _ := search.StructMembersInOrder(e.Root, owner, absFile)
	budget := macroRowBytes
	for _, row := range e.tableRows(lines, declLine, &budget) {
		if hasDesignator(row) {
			for _, el := range row {
				if m := reDesig.FindStringSubmatch(el.text); m != nil && el.line == callLine {
					return Slot{Struct: e.memberHolder(owner, m[1]), Member: m[1]}, true
				}
			}
			continue
		}
		for i, el := range row {
			if el.line != callLine || i >= len(order) {
				continue
			}
			for _, f := range e.elemFuncs(el, &budget) {
				if f.text == fn {
					return Slot{Struct: owner, Member: order[i].Name}, true
				}
			}
		}
	}
	return Slot{}, false
}

const memberCallLimit = 400

// memberCallSites は、型 slot.Struct のメンバー slot.Member を通して、表 table に入って
// いる関数を呼びうる所を返す。受け手の型が辿れて別の型なら外す。辿れないものは unsure に
// 数える（同じ名前のメンバーを持つ別の型かもしれない）。受け手が別の表そのもの
// （`other_ops.read(...)`）なら、その表の中身しか呼ばないので外す。
func (e *Engine) memberCallSites(ctx context.Context, slot Slot, table string) (sites []search.CallSite, unsure int) {
	// `(*p->m)(x)` の古い呼び方も拾う。) を挟むのは (* で始まるときだけ（`if (p->m) (void)x;`
	// は呼び出しではない）
	q := regexp.QuoteMeta(slot.Member)
	pat := `(?:->|\.)\s*` + q + subsPat + `\s*\(|\(\s*\*[^()]*(?:->|\.)\s*` + q + subsPat + `\s*\)\s*\(`
	ms, err := search.Search(ctx, search.Options{
		Pattern: pat, Dir: e.Root, Regex: true, CaseSensitive: true,
		FileGlob: sourceGlob, ContextLines: -1, MaxPerFile: memberCallLimit,
	})
	if err != nil {
		return nil, 0
	}
	reRecv := regexp.MustCompile(`([A-Za-z_]\w*` + subsPat + `(?:\s*(?:->|\.)\s*[A-Za-z_]\w*` + subsPat + `)*|\(\s*\*\s*[A-Za-z_]\w*\s*\))\s*(->|\.)\s*` + regexp.QuoteMeta(slot.Member) + subsPat + `\s*\)?\s*\(`)
	reCall := regexp.MustCompile(pat)
	scopes := map[string][]search.FuncRange{}
	code := map[string][]string{}
	for _, m := range ms {
		lines, err := search.CachedLines(m.File)
		if err != nil {
			continue
		}
		// コメントと文字列の中の `f_op->mmap()` は呼び出しではない
		cl, seen := code[m.File]
		if !seen {
			cl = search.CodeLines(lines)
			code[m.File] = cl
		}
		if m.Line < 1 || m.Line > len(cl) || !reCall.MatchString(cl[m.Line-1]) {
			continue
		}
		// 受け手を読めない形（`arr[i].m(`、`get()->m(`）は、型を辿らずに下の
		// 「メンバーの名前を持つ struct が 1 つ」で決めるか、unsure に数える
		rm := reRecv.FindStringSubmatch(cl[m.Line-1])
		if rm == nil {
			rm = []string{"", "", ""}
		}
		chain := splitChain(rm[1])
		owner, ok := "", false
		if chain != nil {
			owner, ok, _ = e.chainStruct(m.File, m.Line, chain)
		}
		if !ok {
			// 受け手の型が辿れなくても、メンバーの名前を持つ struct が 1 つならそれ
			if u := e.uniqueOwner(slot.Member); u != "" {
				owner, ok = u, true
			}
		}
		if ok && owner != slot.Struct {
			continue
		}
		if !ok {
			unsure++
			continue
		}
		frs, seen := scopes[m.File]
		if !seen {
			frs = search.CachedFunctionRanges(m.File)
			scopes[m.File] = frs
		}
		// `x.read(...)` で x が関数の外の変数なら、それは特定の表。この表でなければ届かない
		// 配列の要素（`arr[i].read(...)`）には、別の表から写した中身が入ることがあるので外さない
		if rm[2] == "." && len(chain) == 1 && chain[0] != table && !strings.Contains(rm[1], "[") {
			local := false
			for _, fr := range frs {
				if fr.Start <= m.Line && m.Line <= fr.End {
					local = funcScope{lines: lines, start: fr.Start, end: fr.End}.isLocal(chain[0])
				}
			}
			if !local {
				continue
			}
		}
		s := search.CallSite{File: m.File, CallLine: m.Line, Indirect: true, Text: strings.TrimSpace(m.Text)}
		for _, fr := range frs {
			if fr.Start <= m.Line && m.Line <= fr.End {
				s.Func, s.Line = fr.Name, fr.Start
			}
		}
		if s.Func != "" {
			sites = append(sites, s)
		}
	}
	return sites, unsure
}

// uniqueMemberSlot は `.m = fn` の行の m を持つ struct がツリーに 1 つだけなら、その型と
// メンバーを返す。
func (e *Engine) uniqueMemberSlot(text, fn string) (Slot, bool) {
	m := regexp.MustCompile(`\.\s*([A-Za-z_]\w*)\s*=\s*(?:\([^()]*\)\s*)?&?\s*` + regexp.QuoteMeta(fn) + `\b`).FindStringSubmatch(text)
	if m == nil {
		return Slot{}, false
	}
	o := e.uniqueOwner(m[1])
	if o == "" {
		return Slot{}, false
	}
	return Slot{Struct: o, Member: m[1]}, true
}

// uniqueOwner は member という名前のメンバーを持つ struct がツリーに 1 つだけなら、その名前を
// 返す（無いか複数なら空）。名前ごとに控える（Linux では struct が何千もあり、毎回全部を見る
// と重い）。
//
// 「無い」も控えるが、索引が作り直されたら（世代が変われば）捨てる。メンバーの表が
// まだ読めていない（読み込み中・失敗）ときの空は答えではないので控えない。
func (e *Engine) uniqueOwner(member string) string {
	g := e.derivedGen()
	if v, ok := e.owners.Load(member); ok {
		return v.(string)
	}
	o := ""
	owners, ready := search.StructsWithMemberReady(e.Root, member)
	if len(owners) == 1 {
		o = owners[0]
	}
	if !ready {
		return o
	}
	return e.storeDerived(&e.owners, g, member, o).(string)
}

// memberHolder は、表の型 owner の初期化子の中で `.member = f` と書かれたとき、member を
// 持つ struct を返す。入れ子の初期化子（`.ops = { .read = f }`）なら、owner ではなく
// owner のメンバーの型（1 段まで）。分からなければ、member の名前を持つ struct が 1 つなら
// それ、それも無ければ owner のまま。
func (e *Engine) memberHolder(owner, member string) string {
	ow, ms, ok := search.StructMembers(e.Root, owner)
	if !ok {
		return owner
	}
	for _, m := range ms {
		if m.Name == member {
			return ow
		}
	}
	var holders []string
	for _, m := range ms {
		t := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m.Type), "*"))
		if t == "" || strings.HasSuffix(strings.TrimSpace(m.Type), "*") {
			continue // ポインタのメンバーは入れ子の初期化子にならない
		}
		if inner, ims, ok := search.StructMembers(e.Root, t); ok {
			for _, im := range ims {
				if im.Name == member {
					holders = append(holders, inner)
				}
			}
		}
	}
	if len(holders) == 1 {
		return holders[0]
	}
	if u := e.uniqueOwner(member); u != "" {
		return u
	}
	return owner
}
