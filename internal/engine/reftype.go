package engine

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// メンバーの名前（state、len、ops）は何十もの構造体にある。`refs state --assign` は
// どの構造体の state かを区別しないので、受け手の式の型を辿って、指定の構造体の
// メンバーへの参照だけを残す。指示付きの初期化子（`.state = X`）は、囲む表の型で決める。

// recvRe は member の直前の受け手の式（`a->b.c->member` の `a->b.c`）を捕まえる。
// anchored なら、text の末尾にある member（書き込まれている出現）だけに当てる。
func recvRe(member string, anchored bool) *regexp.Regexp {
	end := `\b`
	if anchored {
		end = `$`
	}
	return regexp.MustCompile(`([A-Za-z_]\w*(?:\s*(?:->|\.)\s*[A-Za-z_]\w*)*|\(\s*\*\s*[A-Za-z_]\w*\s*\))\s*(?:->|\.)\s*` + regexp.QuoteMeta(member) + end)
}

// memberOwnerAt は file の line 行の text の中の、member への参照の持ち主の struct を返す。
// メンバーへの参照でなければ isMember が false。型を辿れなければ owner が空。
func (e *Engine) memberOwnerAt(absFile string, line int, text, member string) (owner string, isMember bool) {
	return e.memberOwnerWith(absFile, line, text, text, member, recvRe(member, false))
}

// memberOwnerWith は memberOwnerAt の本体。recv を当てるのは head（書き込みの判定では
// 書き込まれている語までの前半）、指示付きの初期化子は行全体の text で見る。
func (e *Engine) memberOwnerWith(absFile string, line int, head, text, member string, recv *regexp.Regexp) (owner string, isMember bool) {
	if m := recv.FindStringSubmatch(head); m != nil {
		if chain := splitChain(m[1]); chain != nil {
			if o, ok, _ := e.chainStruct(absFile, line, chain); ok {
				return o, true
			}
		}
		// 受け手の型が辿れなくても、そのメンバーの名前を持つ struct が 1 つなら型はそれ
		return e.uniqueOwner(member), true
	}
	// `.member = ...`（指示付きの初期化子）: 囲む表の型
	if regexp.MustCompile(`(?:^|[{,\s])\.\s*` + regexp.QuoteMeta(member) + `\s*=`).MatchString(text) {
		for _, fr := range search.CachedFunctionRanges(absFile) {
			if fr.Table && fr.Start <= line && line <= fr.End {
				// 入れ子の初期化子（`.ops = { .read = f }`）なら、内側の型
				return e.memberHolder(e.tableType(absFile, fr.Start), member), true
			}
		}
		return "", true
	}
	return "", false
}

// useMode は参照のうちどの出現を見るか。
type useMode int

const (
	useAny      useMode = iota // すべての出現
	useWrite                   // 書き込んでいる出現（--assign）
	useRead                    // 読んでいる出現（--read。読み書きとアドレスを含む）
	useMayWrite                // 書くかもしれない出現（--assign の別の組。アドレスを関数へ渡す、など）
)

// usePositions は text の中で、mode の出現の語の先頭の位置を返す（useAny なら nil）。
// w は引数へ書き込む呼び出しの判定（nil なら組み込みの表だけ）。
func usePositions(text, word string, mode useMode, w *search.Writers) []int {
	switch mode {
	case useWrite:
		return search.WrittenAt(text, word, w)
	case useRead:
		return search.ReadAt(text, word, w)
	case useMayWrite:
		return search.MayWriteAt(text, word, w)
	}
	return nil
}

// memberPositions は usePositions の、useAny なら語のすべての出現を返す形。
// 型で絞るときは、読み書きを問わず出現ごとに受け手を解く（`a->state + b->state` の
// 2 つ目を見落とさない）。
func memberPositions(text, word string, mode useMode, w *search.Writers) []int {
	if mode != useAny {
		return usePositions(text, word, mode, w)
	}
	var pos []int
	for i := 0; ; {
		j := strings.Index(text[i:], word)
		if j < 0 {
			return pos
		}
		p := i + j
		end := p + len(word)
		if (p == 0 || !isIdentChar(text[p-1])) && (end == len(text) || !isIdentChar(text[end])) {
			pos = append(pos, p)
		}
		i = end
	}
}

// writtenOwners は text の中で member へ書き込んでいる出現それぞれの持ち主を返す。
// `len = skb->len` は左の len（ローカル）への書き込みで、skb->len は読み出し。
// 行のどこかに型のメンバーがあるだけで残すと、ローカルへの代入が型のメンバーへの
// 書き込みに見える（linux の `refs len --assign --type sk_buff` で 10 行混ざった）。
// 書き込みの出現が見つからない行（複数行にまたがる式）は ok が false。
// mode が useRead なら、読んでいる出現で同じことをする（`skb->len = len` の右は読み出し）。
// useAny なら、すべての出現で同じことをする。
// メンバーの名前をそのまま渡している出現（`offsetof(struct T, member)`、メンバーとしてだけ
// 定義されている名前をマクロに渡す `ATTR(x, member)`）もメンバーの使用に数える。offsetof なら
// 型は T、マクロなら型は分からない（空）。
func (e *Engine) writtenOwners(absFile string, line int, text, member string, mode useMode) (owners []string, members int, ok bool) {
	w := search.WritersFor(e.Root)
	pos := memberPositions(text, member, mode, w)
	if len(pos) == 0 {
		return nil, 0, false
	}
	recv := recvRe(member, true)
	for _, p := range pos {
		before := strings.TrimRight(text[:p], " \t")
		if !strings.HasSuffix(before, "->") && !strings.HasSuffix(before, ".") {
			if typ, isArg := w.MemberNameArg(text, p, member); isArg {
				if typ == "" && (defineParam(text, member) || search.LocalNameAt(e.Root, absFile, line, member)) {
					continue // マクロの引数の名前、同じ名前のローカル変数（`IsValid(lxid)`）
				}
				members++
				if typ != "" {
					if ow, _, found := search.StructMembers(e.Root, typ); found {
						typ = ow
					}
				}
				owners = append(owners, typ)
			}
			continue // 裸の名前（ローカル・グローバル）への書き込み
		}
		members++
		if o, isMember := e.memberOwnerWith(absFile, line, text[:p+len(member)], text, member, recv); isMember {
			owners = append(owners, o)
		}
	}
	return owners, members, true
}

// reDefineParams は関数形のマクロの定義の行の、引数の並び。
var reDefineParams = regexp.MustCompile(`^\s*#\s*define\s+[A-Za-z_]\w*\(([^)]*)\)`)

// defineParam は text が関数形のマクロの定義で、name がその引数の名前か
// （`#define IsValid(lxid) ((lxid) != 0)` の lxid はメンバーではない）。
func defineParam(text, name string) bool {
	m := reDefineParams.FindStringSubmatch(text)
	if m == nil {
		return false
	}
	for _, p := range strings.Split(m[1], ",") {
		if strings.TrimSpace(p) == name {
			return true
		}
	}
	return false
}

// filterRefsByType は refs のうち、型 owner の member への参照だけを残す。
// assign なら、書き込まれている出現が owner のメンバーである行だけを残す。
// 第2戻り値は型を辿れずに外した行（型は分からないが、owner のメンバーかもしれない）。
func (e *Engine) filterRefsByType(refs []search.Reference, member, owner string, mode useMode) (kept, unsure []search.Reference) {
	kept = refs[:0:0]
	for _, r := range refs {
		switch e.refOfType(r.File, r.Line, r.Text, member, owner, mode) {
		case typeMatch:
			kept = append(kept, r)
		case typeUnsure:
			unsure = append(unsure, r)
		}
	}
	return kept, unsure
}

const (
	typeOther = iota
	typeMatch
	typeUnsure
)

// refOfType は 1 行が型 owner の member への参照（mode が書き込み・読み出しなら、その出現）かを返す。
// 出現ごとに受け手の型を解き、どれか 1 つが owner なら合う（並びの順には依らない）。
func (e *Engine) refOfType(absFile string, line int, text, member, owner string, mode useMode) int {
	if code := e.codeLine(absFile, line, text); code != "" {
		text = code
	}
	if owners, members, ok := e.writtenOwners(absFile, line, text, member, mode); ok {
		if members == 0 {
			return typeOther
		}
		unsure := false
		for _, o := range owners {
			if e.ownerMatch(o, owner) {
				return typeMatch
			}
			if o == "" {
				unsure = true
			}
		}
		if unsure {
			return typeUnsure
		}
		return typeOther
	}
	o, isMember := e.memberOwnerAt(absFile, line, text, member)
	switch {
	case !isMember:
		return typeOther
	case o == "":
		return typeUnsure
	case e.ownerMatch(o, owner):
		return typeMatch
	}
	return typeOther
}

// isAnonStruct は ctags が名前の無い struct / union に付ける仮の名前（__anon<16進>）か。
func isAnonStruct(name string) bool { return strings.HasPrefix(name, "__anon") }

// ownerMatch は、出現の持ち主 o が --type の owner に合うか。名前の無い入れ子の struct
// （PGPROC の `struct { ... } vxid;` の中の lxid）は、名前で指せないので、それを持つ owner の
// メンバーとして数える。名前の付いた型の struct（`VirtualTransactionId vxid`）は別の型なので
// 数えない（その型で聞けばよい）。
func (e *Engine) ownerMatch(o, owner string) bool {
	if o == owner {
		return true
	}
	if o == "" || owner == "" || !isAnonStruct(o) {
		return false
	}
	return e.anonWithin(owner, o, 4)
}

// anonWithin は owner の中に、名前の無い入れ子の struct として anon があるか（depth 段まで）。
func (e *Engine) anonWithin(owner, anon string, depth int) bool {
	if depth == 0 {
		return false
	}
	_, ms, ok := search.StructMembers(e.Root, owner)
	if !ok {
		return false
	}
	for _, m := range ms {
		t, ok := search.ResolveStructName(e.Root, m.Type)
		if !ok || !isAnonStruct(t) {
			continue
		}
		if t == anon || e.anonWithin(t, anon, depth-1) {
			return true
		}
	}
	return false
}

// typeOwner は --type の指定を struct の名前にする。`PGPROC.vxid`（`->` でもよい）は、PGPROC の
// メンバー vxid の型（名前の無い struct でもよい）。label は表示に使う名前（名前の無い struct
// なら指定のまま）。辿れなければ err。
func (e *Engine) typeOwner(typ string) (owner, label string, err error) {
	typ = strings.TrimSpace(typ)
	path := strings.Split(strings.ReplaceAll(typ, "->", "."), ".")
	owner = strings.TrimSpace(path[0])
	if ow, _, ok := search.StructMembers(e.Root, owner); ok {
		owner = ow
	}
	if len(path) == 1 {
		return owner, owner, nil
	}
	for _, name := range path[1:] {
		name = strings.TrimSpace(name)
		_, ms, ok := search.StructMembers(e.Root, owner)
		if !ok {
			return "", "", errors.New("--type " + typ + ": the members of " + owner + " are not known")
		}
		next := ""
		for _, m := range ms {
			if m.Name == name {
				if t, ok := search.ResolveStructName(e.Root, m.Type); ok {
					next = t
				} else {
					return "", "", errors.New("--type " + typ + ": " + owner + "." + name + " is not a struct or union (" + strings.TrimSpace(m.Type) + ")")
				}
				break
			}
		}
		if next == "" {
			return "", "", errors.New("--type " + typ + ": " + owner + " has no member " + name)
		}
		owner = next
	}
	label = owner
	if isAnonStruct(owner) {
		label = typ
	}
	return owner, label, nil
}

// ---- 同じ名前のメンバーと変数 ----

// nameUses は、名前が struct のメンバーとしても、変数（グローバル・static）としても
// 定義されているときに、行ごとにどちらとして使っているかを判定する。postgres の
// currentCommandId は TransactionStateData のメンバーで、同じファイルの static 変数
// でもあり、参照の一覧では区別が付かない。
type nameUses struct {
	word      string
	collide   bool            // メンバーとそれ以外の両方の定義がある
	memberDef map[string]bool // メンバーとして宣言している行（"file:line"）
	re        *regexp.Regexp
	code      map[string][]string
	w         *search.Writers
}

func (e *Engine) newNameUses(word string) *nameUses {
	u := &nameUses{word: word, memberDef: map[string]bool{}, code: map[string][]string{},
		re: regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`), w: search.WritersFor(e.Root)}
	hits, _ := search.CtagsFindDefinitions(word, e.Root)
	member, other := false, false
	for _, h := range hits {
		if h.Kind == "member" {
			member = true
			u.memberDef[locKey(e.Abs(h.File), h.Line)] = true
		} else {
			other = true
		}
	}
	u.collide = member && other
	return u
}

func locKey(absFile string, line int) string {
	return search.FileKey(absFile) + ":" + strconv.Itoa(line)
}

// at は 1 行の使い方を返す: メンバーとして（`->w` / `.w` かメンバーの宣言）、
// 変数として（裸の w）。mode が書き込み・読み出しなら、その出現だけを見る。
func (u *nameUses) at(absFile string, line int, text string, mode useMode) (member, variable bool) {
	if u.memberDef[locKey(absFile, line)] {
		return true, false
	}
	cl, ok := u.code[absFile]
	if !ok {
		if lines, err := search.CachedLines(absFile); err == nil {
			cl = search.CodeLines(lines)
		}
		u.code[absFile] = cl
	}
	if line >= 1 && line <= len(cl) {
		text = cl[line-1]
	}
	pos := usePositions(text, u.word, mode, u.w)
	if len(pos) == 0 {
		for _, l := range u.re.FindAllStringIndex(text, -1) {
			pos = append(pos, l[0])
		}
	}
	for _, p := range pos {
		before := strings.TrimRight(text[:p], " \t")
		if strings.HasSuffix(before, "->") || strings.HasSuffix(before, ".") {
			member = true
		} else {
			variable = true
		}
	}
	return member, variable
}

// asLabel は Ref.As に入れる言い方。
func asLabel(member, variable bool) string {
	switch {
	case member && variable:
		return "member,var"
	case member:
		return "member"
	case variable:
		return "var"
	}
	return ""
}

// keepVariable は refs のうち、名前を変数として使っている行だけを残す（--global）。
func (e *Engine) keepVariable(refs []search.Reference, u *nameUses, mode useMode) []search.Reference {
	out := refs[:0:0]
	for _, r := range refs {
		if _, v := u.at(r.File, r.Line, r.Text, mode); v {
			out = append(out, r)
		}
	}
	return out
}

// noteUses は、名前がメンバーと変数の両方に使われているとき、行ごとにどちらかを付ける。
func (e *Engine) noteUses(_ context.Context, refs []Ref, u *nameUses, mode useMode) {
	if !u.collide {
		return
	}
	for i := range refs {
		m, v := u.at(e.Abs(refs[i].File), refs[i].Line, refs[i].Text, mode)
		refs[i].As = asLabel(m, v)
	}
}
