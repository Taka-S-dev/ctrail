package engine

import (
	"context"
	"errors"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- members ----

// Field は struct / union のメンバー1つ。
type Field struct {
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
	// FuncPtr は関数ポインタのメンバー。ここを通る呼び出しの行き先は targets で引く
	FuncPtr bool `json:"func_ptr,omitempty"`
	Line    int  `json:"line,omitempty"` // 宣言の行（本体を読めたときだけ）
	// Cond はメンバーを囲む #if（定義そのものを囲むものは除く。外側から）
	Cond []string `json:"cond,omitempty"`
	// Bits はビットフィールドの幅の式
	Bits string `json:"bits,omitempty"`
	// Array は配列の大きさの式（外側から。`[]` は ""）、ArrayLen はその値（決まらなければ -1）
	Array    []string `json:"array,omitempty"`
	ArrayLen []int64  `json:"array_len,omitempty"`
	// Kind は、その場で定義された入れ子の struct / union のときの "struct" / "union"。
	// 中身は Fields（名前の無い入れ子のメンバーは、外側の名前で触れる）
	Kind   string  `json:"kind,omitempty"`
	Fields []Field `json:"fields,omitempty"`
	// Macro は、マクロがメンバーを作る文（`DECLARE_BITMAP(x, 8);`）で、宣言子を読めないこと
	Macro bool `json:"macro,omitempty"`
	// 以下は --layout のときだけ。Offset は外側の struct の先頭からのバイト、Bit はその中の
	// ビット（ビットフィールドだけ）。Size はバイト（ビットフィールドは型の大きさ）
	Offset *int64 `json:"offset,omitempty"`
	Bit    *int64 `json:"bit,omitempty"`
	Size   *int64 `json:"size,omitempty"`
	// RelOffset は、前に大きさの分からないメンバー After があって位置が決まらないときの、
	// After の終わりからのバイト（After の終わりが整列に合うと仮定した見積もり）
	RelOffset *int64 `json:"rel_offset,omitempty"`
	After     string `json:"after,omitempty"`
	// NotCounted は #else / #elif の枝のメンバーで、配置に数えなかったこと
	NotCounted bool `json:"not_counted,omitempty"`
}

// StructLayout は配置の見積もりのまとめ。
type StructLayout struct {
	ABI   string `json:"abi"`
	Size  int64  `json:"size,omitempty"`
	Align int64  `json:"align,omitempty"`
	// Stopped は大きさの分からないメンバーで見積もりを止めたこと（その理由）。その先の
	// メンバーにはオフセットが無い
	Stopped string `json:"stopped,omitempty"`
	// Conditional は #if の中にあって、あるものとして数えたメンバーの数。WithoutConditional は
	// それらを全部除いたときの大きさ（決まったときだけ）
	Conditional        int      `json:"conditional,omitempty"`
	WithoutConditional *int64   `json:"without_conditional,omitempty"`
	Notes              []string `json:"notes,omitempty"`
}

type MembersResult struct {
	Type   string `json:"type"`             // 渡された型名
	Struct string `json:"struct,omitempty"` // 辿り着いた struct / union の名前
	Kind   string `json:"kind,omitempty"`   // "struct" / "union"（本体を読めたとき）
	Def    *Loc   `json:"def,omitempty"`
	// Order は並びの順: "declaration"（本体を読んだ）か "name"（索引の表。本体を読めなかった）
	Order  string        `json:"order,omitempty"`
	Fields []Field       `json:"fields"`
	Layout *StructLayout `json:"layout,omitempty"`
	Hint   string        `json:"hint,omitempty"`
}

// MembersOptions は members の問い合わせ。
type MembersOptions struct {
	Type   string
	Layout bool   // オフセットと大きさを見積もる
	ABI    string // "lp64"（既定）/ "ilp32" / "llp64"
}

var reFuncPtrType = regexp.MustCompile(`\(\s*\*`)

// Members は型（typedef 名・struct のタグ名）のメンバーを並べる。typedef は辿る。
func (e *Engine) Members(ctx context.Context, typ string) (MembersResult, error) {
	return e.MembersWith(ctx, MembersOptions{Type: typ})
}

// MembersWith は Members に配置の見積もりの指定を足したもの。メンバーは本体から書かれた
// 順に読み、#if の条件・ビット幅・配列の大きさ・入れ子の中身を添える。本体を読めなければ
// 索引の表（名前の順）に落ちる。
func (e *Engine) MembersWith(ctx context.Context, o MembersOptions) (MembersResult, error) {
	typ := strings.TrimSpace(o.Type)
	res := MembersResult{Type: o.Type, Fields: []Field{}}
	if typ == "" {
		return res, errors.New("pass a type name")
	}
	abi, ok := parseABI(o.ABI)
	if !ok {
		return res, errors.New("abi must be lp64, ilp32 or llp64")
	}
	owner, members, ok := search.StructMembers(e.Root, typ)
	res.Struct = owner
	body, ambiguous, haveBody := search.StructBodyOf(e.Root, owner, "")
	if !ok && !haveBody {
		res.Hint = "no members found for '" + typ + "'; it may not be a struct or union, or the ctags index (`ctrail index`) may be missing"
		if types := e.typeNames(); types != nil && !e.knownName(ctx, typ) {
			res.Hint = e.unknownNameHint(typ, "struct, union or typedef", types)
		}
		return res, nil
	}
	res.Def = e.structDef(ctx, owner)
	if !haveBody {
		// 同じ名前の struct が別のファイルにもあると、ctags の表ではメンバーが重なる
		res.Order = "name"
		seen := map[string]bool{}
		for _, m := range members {
			typ := strings.TrimSpace(m.Type)
			if seen[m.Name+"\x00"+typ] {
				continue
			}
			seen[m.Name+"\x00"+typ] = true
			res.Fields = append(res.Fields, Field{Name: m.Name, Type: typ, FuncPtr: reFuncPtrType.MatchString(m.Type)})
		}
		res.Hint = "the body could not be read, so members come from the index in name order, without #if conditions"
		if o.Layout {
			res.Layout = &StructLayout{ABI: abi.Name, Stopped: "the body of the type could not be read"}
		}
		return res, nil
	}
	res.Order = "declaration"
	res.Kind = body.Kind
	res.Def = &Loc{File: e.Rel(body.File), Line: body.Line}
	env := e.newLayoutEnv(ctx, abi)
	lc := &layoutConds{e: e, cache: map[string][]string{}}
	var bl *bodyLayout
	if o.Layout {
		env.skip = lc.notCounted
		l := env.layoutBody(body, env.skip)
		bl = &l
		res.Layout = &StructLayout{ABI: abi.Name, Stopped: l.stopped}
		if l.stopped == "" {
			res.Layout.Size, res.Layout.Align = l.size, l.align
		}
	}
	res.Fields = e.bodyFields(body, bl, 0, env, lc)
	if res.Layout != nil {
		res.Layout.Conditional = countConditional(res.Fields)
		if res.Layout.Conditional > 0 && res.Layout.Stopped == "" {
			// #if の中のメンバーを全部外した大きさも添える（どちらの設定でも読めるように）
			env.cache = map[string]sized{}
			env.skip = func(b *search.StructBody, m search.BodyMember) bool { return len(lc.of(b, m.Line)) > 0 }
			if l := env.layoutBody(body, env.skip); l.stopped == "" {
				res.Layout.WithoutConditional = &l.size
			}
		}
		if body.Pragma || env.pragma {
			res.Layout.Notes = append(res.Layout.Notes, "a #pragma pack is in the file of a definition; it is not read, so offsets assume natural alignment")
		}
		if len(env.ambiguous) > 0 {
			res.Layout.Notes = append(res.Layout.Notes, "several different definitions of "+strings.Join(env.ambiguous, ", ")+"; the first one was used")
		}
	}
	if ambiguous {
		res.Hint = "struct " + owner + " has several different definitions in the tree; this is the one in " + res.Def.File
	}
	return res, nil
}

func countConditional(fs []Field) int {
	n := 0
	for _, f := range fs {
		if len(f.Cond) > 0 && !f.NotCounted && f.Offset != nil {
			n++
		}
		n += countConditional(f.Fields)
	}
	return n
}

// bodyFields は本体のメンバーを Field にする。bl は配置（nil なら見積もらない）、base は
// 外側の struct の先頭からのバイト。
func (e *Engine) bodyFields(b *search.StructBody, bl *bodyLayout, base int64, env *layoutEnv, lc *layoutConds) []Field {
	out := make([]Field, 0, len(b.Members))
	for i, m := range b.Members {
		f := Field{Name: m.Name, Type: memberType(m), FuncPtr: m.FuncPtr, Line: m.Line, Bits: m.Bits, Macro: m.Macro}
		f.Cond = lc.of(b, m.Line)
		if len(m.Array) > 0 {
			f.Array = m.Array
			for _, d := range m.Array {
				v, flex, ok := env.eval(d)
				switch {
				case flex:
					v = 0
				case !ok:
					v = -1
				}
				f.ArrayLen = append(f.ArrayLen, v)
			}
		}
		var sl *slot
		if bl != nil && i < len(bl.slots) {
			sl = &bl.slots[i]
			f.NotCounted = sl.skip
			if sl.known && sl.rel != "" {
				off := sl.bitOff / 8
				size := sl.size
				f.RelOffset, f.After, f.Size = &off, sl.rel, &size
			} else if sl.known {
				off := base + sl.bitOff/8
				size := sl.size
				f.Offset, f.Size = &off, &size
				if sl.width >= 0 {
					bit := sl.bitOff % 8
					f.Bit = &bit
				}
			}
		}
		if m.Nested != nil {
			f.Kind = m.Nested.Kind
			var nbl *bodyLayout
			nbase := base
			if sl != nil && sl.nested != nil {
				nbl = sl.nested
				if f.Offset != nil && m.Ptr == 0 && !m.FuncPtr {
					nbase = *f.Offset
				} else {
					nbl = nil // 位置の決まらない、またはポインタの先の中身には位置を付けない
				}
			}
			f.Fields = e.bodyFields(m.Nested, nbl, nbase, env, lc)
		}
		out = append(out, f)
	}
	return out
}

// memberType は表示する型（`char *`、`void (*)()`、`struct { ... }`）。
func memberType(m search.BodyMember) string {
	t := m.Type
	if m.Macro {
		return m.Text
	}
	if m.FuncPtr {
		return t + " (*)()"
	}
	if m.Ptr > 0 {
		t += " " + strings.Repeat("*", m.Ptr)
	}
	return t
}

// layoutConds はメンバーの行を囲む #if を、定義そのものを囲むものを除いて引く。
type layoutConds struct {
	e     *Engine
	cache map[string][]string
}

func (lc *layoutConds) at(file string, line int) []string {
	key := file + ":" + strconv.Itoa(line)
	if c, ok := lc.cache[key]; ok {
		return c
	}
	c := condAt(file, line)
	lc.cache[key] = c
	return c
}

func (lc *layoutConds) of(b *search.StructBody, line int) []string {
	if b.File == "" || line < 1 {
		return nil
	}
	full := lc.at(b.File, line)
	outer := lc.at(b.File, b.DefLine)
	if len(full) < len(outer) {
		return nil
	}
	for i := range outer {
		if full[i] != outer[i] {
			return full
		}
	}
	if len(full) == len(outer) {
		return nil
	}
	return full[len(outer):]
}

// notCounted は #else / #elif の枝のメンバー（配置では、各 #if の最初の枝を生きているとみなす）。
func (lc *layoutConds) notCounted(b *search.StructBody, m search.BodyMember) bool {
	for _, c := range lc.of(b, m.Line) {
		if strings.HasSuffix(c, elseMark) || strings.HasPrefix(c, "else of ") || strings.HasPrefix(c, "elif ") {
			return true
		}
	}
	return false
}

// newLayoutEnv は索引を引く配置の見積もりの口を作る。
func (e *Engine) newLayoutEnv(ctx context.Context, abi abiSpec) *layoutEnv {
	resolve := search.ConstResolver(ctx, e.Root, 400)
	isType := search.CastTypes(e.Root)
	env := &layoutEnv{abi: abi, busy: map[string]bool{}, cache: map[string]sized{}}
	env.typedef = func(name string) (string, bool) { return search.TypedefOf(e.Root, name) }
	env.body = func(tag string) (*search.StructBody, bool) {
		b, amb, ok := search.StructBodyOf(e.Root, tag, "")
		if ok && amb {
			env.ambiguous = append(env.ambiguous, "struct "+tag)
		}
		if ok && b.Pragma {
			env.pragma = true
		}
		return b, ok
	}
	evals := map[string][3]int64{}
	env.eval = func(expr string) (int64, bool, bool) {
		expr = strings.TrimSpace(expr)
		if expr == "" {
			return 0, true, true
		}
		if v, ok := evals[expr]; ok {
			return v[0], v[1] == 1, v[2] == 1
		}
		v, ok := search.EvalConstExpr(expr, resolve, isType)
		flex := false
		if !ok && reIdent.MatchString(expr) && search.MacroIsEmpty(e.Root, expr) {
			v, flex, ok = 0, true, true
		}
		evals[expr] = [3]int64{v, b2i(flex), b2i(ok)}
		return v, flex, ok
	}
	return env
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// structDef は struct / union の定義の場所（無ければ nil）。
func (e *Engine) structDef(ctx context.Context, name string) *Loc {
	if name == "" {
		return nil
	}
	d, err := e.Definition(ctx, name, "", "")
	if err != nil {
		return nil
	}
	// 前方宣言（`typedef struct X X;`、`struct X;`）より、本体（{ のある行）を持つ定義を選ぶ
	var first *Loc
	for _, h := range d.Hits {
		if h.Kind != "struct" && h.Kind != "union" {
			continue
		}
		loc := &Loc{File: h.File, Line: h.Line}
		if first == nil {
			first = loc
		}
		if lines, err := search.CachedLines(e.Abs(h.File)); err == nil && h.Line >= 1 && h.Line <= len(lines) {
			l := lines[h.Line-1]
			next := ""
			if h.Line < len(lines) {
				next = lines[h.Line]
			}
			if strings.Contains(l, "{") || strings.HasPrefix(strings.TrimSpace(next), "{") {
				return loc
			}
		}
	}
	return first
}

// ---- typeof ----

type TypeOfResult struct {
	Expr   string `json:"expr"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Struct string `json:"struct,omitempty"` // 式の型の struct / union（辿れなければ空）
	Def    *Loc   `json:"def,omitempty"`
	// Type は、型までは読めたが struct / union ではないときのその型（`const char *`）、
	// FuncPtr はそれが関数ポインタであること
	Type    string `json:"type,omitempty"`
	FuncPtr bool   `json:"func_ptr,omitempty"`
	Hint    string `json:"hint,omitempty"`
}

// reChain は `s->method`、`file.f_op`、`(*p)->ops` の識別子の並び。
var reChainSep = regexp.MustCompile(`\s*(?:->|\.)\s*`)
var reIdent = regexp.MustCompile(`^[A-Za-z_]\w*$`)

// splitChain は `s->method->ssl_read` を ["s" "method" "ssl_read"] にする。
// 識別子だけの並びでなければ nil（配列の添字や呼び出しの戻り値は辿れない）。
var reSubscript = regexp.MustCompile(`\s*\[[^\[\]]*\]`)

func splitChain(expr string) []string {
	// 配列の要素（`ops[i].read`）の型は、配列の宣言の型で決まる
	for prev := ""; prev != expr; {
		prev, expr = expr, reSubscript.ReplaceAllString(expr, "")
	}
	expr = strings.TrimSpace(strings.NewReplacer("(*", "", ")", "", "&", "", "*", "").Replace(expr))
	parts := reChainSep.Split(expr, -1)
	for _, p := range parts {
		if !reIdent.MatchString(p) {
			return nil
		}
	}
	return parts
}

// TypeOf は file の line 行で見える式（`s->method` など）の型を struct まで辿る。
// 宣言と ctags の型表から読むので、キャストや void * を挟むと辿れない。
func (e *Engine) TypeOf(ctx context.Context, file string, line int, expr string) (TypeOfResult, error) {
	abs := e.Abs(file)
	res := TypeOfResult{Expr: expr, File: e.Rel(abs), Line: line}
	chain := splitChain(expr)
	if chain == nil {
		return res, errors.New("pass a variable or a member chain such as s->method or file.f_op")
	}
	owner, ok, err := e.chainStruct(abs, line, chain)
	if err != nil {
		return res, err
	}
	if !ok {
		res.Hint = "could not follow the type of '" + expr + "' to a struct (a cast, a void pointer or a macro type is in the way, or the ctags index is missing)"
		// 型までは読めて、それが struct でないなら、そう言う（関数ポインタのメンバーなど）
		if b, err := os.ReadFile(abs); err == nil {
			if typ, ok := search.ChainTypeInText(e.Root, string(b), line, chain); ok {
				if named, fp := search.FuncPtrType(e.Root, typ); fp {
					if named == "" {
						named = strings.TrimSpace(typ)
					}
					res.Type, res.FuncPtr = named, true
					res.Hint = "`targets " + res.File + ":" + strconv.Itoa(line) + "` lists the functions a call through it can reach"
				} else {
					res.Type = strings.TrimSpace(typ)
					res.Hint = ""
				}
			}
		}
		return res, nil
	}
	res.Struct = owner
	res.Def = e.structDef(ctx, owner)
	return res, nil
}

func (e *Engine) chainStruct(abs string, line int, chain []string) (string, bool, error) {
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", false, err
	}
	owner, ok := search.ChainStructInText(e.Root, string(b), line, chain)
	return owner, ok, nil
}

// ---- targets ----

// SetAt は関数をポインタに入れている行。どの関数が入るかは、その行が実行される条件
// （`if (qual == NULL) ps->ExecProcNode = ExecSeqScan;`）と #if で決まることが多いので、
// 行ごとに添える。
type SetAt struct {
	File string   `json:"file"`
	Line int      `json:"line"`
	When []string `json:"when,omitempty"`
	Cond *Cond    `json:"cond,omitempty"`
}

// Target は関数ポインタのメンバーに入れられている関数の1つ。
type Target struct {
	Func string `json:"func"`
	Def  *Loc   `json:"def,omitempty"` // 関数の定義（見つからなければ空: マクロや外部の関数）
	// At はその関数をメンバーに名前で入れている所（`.m = f`、`p->m = f`。最初の数か所）
	At []SetAt `json:"at,omitempty"`
	// ByPosition は位置で並べた表で、そのメンバーの位置にある所（最初の数か所）。
	// 本体に入れ子の struct があると数え違えるので、その行で確かめる
	ByPosition []Loc `json:"by_position,omitempty"`
	// ParamOf は入れているのが関数ではなく、この関数の引数であること。
	// 行き先はその関数の呼び出し元が渡す値で決まる
	ParamOf string `json:"param_of,omitempty"`
	// Places は入れている所の総数（At と ByPosition は最初の数か所だけ）
	Places int `json:"places"`
	// Struct はそこで入れている先の型。空なら型を辿れなかった
	Struct string `json:"struct,omitempty"`
	// MadeBy は、関数がマクロの呼び出しで作られていて、Def がその呼び出しの行であること。
	// マクロの名前
	MadeBy string `json:"made_by,omitempty"`
}

type TargetsResult struct {
	Member   string   `json:"member"`
	Struct   string   `json:"struct,omitempty"`   // 絞り込みに使った型（分からなければ空）
	Receiver string   `json:"receiver,omitempty"` // FILE:LINE から引いたときの呼び出しの式
	Call     *Loc     `json:"call,omitempty"`
	Targets  []Target `json:"targets"`
	// Untyped は型を辿れなかった所で入れられている関数。同じ名前の別の型のメンバーかもしれない
	Untyped []Target `json:"untyped,omitempty"`
	// OtherTypes は別の型のメンバーとして入れている件数（絞り込みで外した）
	OtherTypes int `json:"other_types,omitempty"`
	// Table は、呼び出しの受け手が名前の付いた表（`idle_sched_class.pick_task(...)`）で
	// あること。その表に入れている関数だけを行き先にした
	Table string `json:"table,omitempty"`
	// OtherTables は Table のとき、同じ型の別の表に入れている件数（外した）
	OtherTables int `json:"other_tables,omitempty"`
	// Pointer は、メンバーではなく関数の外の関数ポインタの変数（`(*ExecutorRun_hook)(...)`）を
	// 通す呼び出しであること。行き先はその変数への代入から集めた
	Pointer   bool   `json:"pointer,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

type TargetsOptions struct {
	Member string // メンバー名（File と Line を渡したときは呼び出しから読む）
	Struct string // メンバーの持ち主の型。空なら絞らない
	File   string
	Line   int
	Dir    string
	// anyTable は、受け手が表の要素（`ops[i].read(...)`）でも、その名前の表だけに絞らない
	anyTable bool
	// table は、File と Line を渡さずに受け手の表の名前を言うとき（その表に無ければ型だけで引く）
	table string
	// noDefs は行き先の定義を引かない（callees が名前と数だけを出すとき。1 件ごとに索引を引く）
	noDefs bool
}

const targetsSiteLimit = 3000

// Targets は関数ポインタのメンバー（ops->read など）を通る呼び出しの行き先の候補を、
// そのメンバーに関数を入れている所から集める。`.read = f`（指示付きの初期化子）と
// `p->read = f`（代入）を見る。位置で並べた初期化子（`{ f, g }`）、ポインタのコピー、
// マクロが作る表は見えない。
//
// file と line を渡すと、その行の関数ポインタ経由の呼び出しから、メンバー名と
// 持ち主の型を読む（callees が indirect として出す呼び出し）。
func (e *Engine) Targets(ctx context.Context, o TargetsOptions) (TargetsResult, error) {
	res := TargetsResult{Member: o.Member, Struct: o.Struct, Targets: []Target{}}
	// subscript は配列のメンバーの要素を呼ぶ行（`p->tbl[i](x)`）、rowOf は受け手が配列の要素
	subscript, rowOf := false, false
	if o.File != "" && o.Line > 0 {
		abs := e.Abs(o.File)
		hits, _, err := search.FindCalleesInRange(abs, o.Line, o.Line, e.Root)
		if err != nil {
			return res, err
		}
		var picked *search.CalleeHit
		for i := range hits {
			if hits[i].Indirect && (o.Member == "" || hits[i].Name == o.Member) {
				picked = &hits[i]
				break
			}
		}
		if picked == nil {
			// メンバーではなく、関数の外の関数ポインタの変数を呼ぶ行（`(*hook)(x)`、`hook(x)`）
			if v := e.ptrVarCallAt(ctx, abs, o.Line, o.Member); v != "" {
				return e.ptrVarTargetsResult(ctx, v, o, &Loc{File: e.Rel(abs), Line: o.Line})
			}
			return res, errors.New("no call through a function-pointer member or variable on " + e.Rel(abs) + ":" + strconv.Itoa(o.Line) + "; pass the member name instead")
		}
		res.Member = picked.Name
		res.Receiver = picked.Receiver
		res.Call = &Loc{File: e.Rel(abs), Line: o.Line}
		if res.Struct == "" && picked.Receiver != "" {
			if chain := splitChain(picked.Receiver); chain != nil {
				if owner, ok, _ := e.chainStruct(abs, o.Line, chain); ok {
					res.Struct = owner
				}
			}
		}
		subscript = picked.Subscript
		if !o.anyTable {
			res.Table = namedReceiver(abs, o.Line, picked.Receiver, picked.Name)
		}
		rowOf = strings.Contains(picked.Receiver, "[")
	}
	if o.table != "" && !o.anyTable {
		res.Table, rowOf = o.table, true
	}
	if !reIdent.MatchString(res.Member) {
		return res, errors.New("pass a member name, or FILE:LINE of a call through a member")
	}
	// 名前だけで聞かれ、その名前のメンバーを持つ struct が無く、関数の外の変数なら、
	// 関数ポインタの変数（フック）として答える
	if o.File == "" && o.Struct == "" && len(search.StructsWithMember(e.Root, res.Member)) == 0 && e.isPtrVar(ctx, res.Member) {
		return e.ptrVarTargetsResult(ctx, res.Member, o, nil)
	}
	// 受け手の型が辿れなくても、そのメンバーの名前を持つ struct が 1 つなら型はそれ
	if res.Struct == "" {
		res.Struct = e.uniqueOwner(res.Member)
	}
	if res.Struct != "" {
		if owner, _, ok := search.StructMembers(e.Root, res.Struct); ok {
			res.Struct = owner
		}
	}

	scope, err := e.Dir(o.Dir)
	if err != nil {
		return res, err
	}
	sites, _, truncated, err := search.FindRefSites(ctx, search.RefQuery{
		Word: res.Member, Root: e.Root, Scope: scope, AssignOnly: true, Limit: targetsSiteLimit,
	})
	if err != nil {
		return res, err
	}
	res.Truncated = truncated

	reAssigned := regexp.MustCompile(`(?:\.|->)\s*` + regexp.QuoteMeta(res.Member) +
		`\s*=\s*(?:\([^()]*\)\s*)?&?\s*([A-Za-z_]\w*)\s*(?:[,;}]|$)`)
	reOwnerExpr := regexp.MustCompile(`([A-Za-z_]\w*` + subsPat + `(?:\s*(?:->|\.)\s*[A-Za-z_]\w*` + subsPat + `)*)\s*(?:->|\.)\s*` + regexp.QuoteMeta(res.Member) + `\s*=`)

	typed := map[string]*Target{}
	untyped := map[string]*Target{}
	var typedOrder, untypedOrder []string
	declOwner := map[string]string{} // 表の初期化子の宣言行 → 型（同じ表を何度も読まない）
	for _, s := range sites {
		m := reAssigned.FindStringSubmatch(s.Text)
		if m == nil {
			continue
		}
		fn := m[1]
		if fn == "NULL" || fn == "nullptr" || fn == "0" {
			continue
		}
		owner := e.siteOwner(s, res.Member, reOwnerExpr, declOwner)
		if res.Table != "" && e.siteTableName(s, reOwnerExpr) != res.Table {
			res.OtherTables++
			continue
		}
		at := SetAt{File: e.Rel(s.File), Line: s.CallLine}
		bucket, order := typed, &typedOrder
		switch {
		case owner == "":
			bucket, order = untyped, &untypedOrder
		case res.Struct != "" && owner != res.Struct:
			res.OtherTypes++
			continue
		}
		key := fn + "\x00" + owner
		t := bucket[key]
		if t == nil {
			t = &Target{Func: fn, Struct: owner}
			bucket[key] = t
			*order = append(*order, key)
		}
		if t.ParamOf == "" && !s.Table && s.Func != "" && isParamOf(s, fn) {
			t.ParamOf = s.Func
		}
		t.Places++
		if len(t.At) < 3 {
			t.At = append(t.At, at)
		}
	}
	collect := func(bucket map[string]*Target, order []string) []Target {
		out := make([]Target, 0, len(order))
		for _, k := range order {
			t := bucket[k]
			if t.ParamOf != "" || o.noDefs {
				out = append(out, *t)
				continue
			}
			near := ""
			if len(t.At) > 0 {
				near = t.At[0].File
			} else if len(t.ByPosition) > 0 {
				near = t.ByPosition[0].File
			}
			if d, err := e.Definition(ctx, t.Func, near, ""); err == nil {
				for _, h := range d.Hits {
					if h.Kind == "func" || h.Kind == kindMacroUse {
						t.Def = &Loc{File: h.File, Line: h.Line}
						t.MadeBy = h.MadeBy
						break
					}
				}
			}
			out = append(out, *t)
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Func < out[j].Func })
		return out
	}
	// 位置で並べた表（`{ BIO_TYPE_FILE, "FILE pointer", file_write, ... }`）は
	// メンバー名が書かれないので、型が分かるときだけ、その型の表の何番目かで読む
	if res.Struct != "" {
		pos, capped := e.positionalTargets(ctx, res.Struct, res.Member, scope)
		res.Truncated = res.Truncated || capped
		for _, pt := range pos {
			if res.Table != "" {
				name := pt.table
				if name == "" {
					_, name = e.tableDecl(e.Abs(pt.at.File), pt.decl)
				}
				if name != res.Table {
					res.OtherTables++
					continue
				}
			}
			key := pt.fn + "\x00" + res.Struct
			t := typed[key]
			if t == nil {
				t = &Target{Func: pt.fn, Struct: res.Struct}
				typed[key] = t
				typedOrder = append(typedOrder, key)
			}
			t.Places++
			if len(t.ByPosition) < 3 {
				t.ByPosition = append(t.ByPosition, pt.at)
			}
		}
	}
	// 配列のメンバー（`PARSE_FN tbl[4];`）は、要素への代入と `.tbl = { f, g }` を見る
	if subscript || len(typed) == 0 && len(untyped) == 0 {
		stores, cut, err := e.arrayStores(ctx, res.Member, scope, true)
		if err != nil {
			return res, err
		}
		res.Truncated = res.Truncated || cut
		for _, st := range stores {
			owner := e.arrayOwner(st.site, res.Member, declOwner)
			bucket, order := typed, &typedOrder
			switch {
			case owner == "":
				bucket, order = untyped, &untypedOrder
			case res.Struct != "" && owner != res.Struct:
				res.OtherTypes++
				continue
			}
			key := st.fn + "\x00" + owner
			t := bucket[key]
			if t == nil {
				t = &Target{Func: st.fn, Struct: owner}
				bucket[key] = t
				*order = append(*order, key)
			}
			if t.ParamOf == "" && !st.site.Table && st.site.Func != "" && isParamOf(st.site, st.fn) {
				t.ParamOf = st.site.Func
			}
			t.Places++
			if len(t.At) < 3 {
				t.At = append(t.At, SetAt{File: st.at.File, Line: st.at.Line})
			}
		}
	}
	// 受け手 `cur[i]` は、表そのものではなく表を指すポインタかもしれない。その名前の表に
	// 何も無ければ、型だけで引き直す
	if res.Table != "" && rowOf && len(typed) == 0 && len(untyped) == 0 {
		o.anyTable = true
		return e.Targets(ctx, o)
	}
	res.Targets = collect(typed, typedOrder)
	res.Untyped = collect(untyped, untypedOrder)
	if !o.noDefs {
		e.noteTargets(ctx, res.Targets)
		e.noteTargets(ctx, res.Untyped)
	}
	switch {
	case len(res.Targets) == 0 && len(res.Untyped) == 0:
		res.Hint = "nothing is assigned to ." + res.Member + " by name"
		if res.Struct == "" {
			res.Hint += ", and tables filled by position are read only when the owner type is known: pass --type STRUCT or FILE:LINE of the call"
		} else {
			res.Hint += " or by position in a table of " + res.Struct + "; the pointer may be copied from another one or set by a macro: `refs " + res.Member + "` can find those"
		}
	case res.Struct == "":
		res.Hint = "the owner type is unknown, so every ." + res.Member + " in the tree is listed; pass --type STRUCT (or FILE:LINE of the call) to narrow"
	case res.Table != "":
		res.Hint = "the call goes through the table " + res.Table + " itself, so only what " + res.Table + " holds is listed"
	}
	return res, nil
}

// noteTargets は行き先を入れている各行に、実行の条件と #if の条件を付ける。
func (e *Engine) noteTargets(ctx context.Context, ts []Target) {
	var ptrs []*SetAt
	for i := range ts {
		for k := range ts[i].At {
			ptrs = append(ptrs, &ts[i].At[k])
		}
	}
	locs := make([]Loc, len(ptrs))
	for i, p := range ptrs {
		locs[i] = Loc{File: p.File, Line: p.Line}
	}
	var g guardCache
	for i, c := range e.condNotes(ctx, locs) {
		ptrs[i].Cond = c
		ptrs[i].When = g.at(e.Abs(ptrs[i].File), ptrs[i].Line)
	}
}

// isParamOf は fn が s を囲む関数の引数かを返す（定義の行から `{` までに名前がある）。
func isParamOf(s search.CallSite, fn string) bool {
	lines, err := search.CachedLines(s.File)
	if err != nil || s.Line < 1 {
		return false
	}
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(fn) + `\b`)
	for i := s.Line; i <= len(lines) && i < s.Line+20 && i < s.CallLine; i++ {
		l := lines[i-1]
		if j := strings.Index(l, "{"); j >= 0 {
			return re.MatchString(l[:j])
		}
		if re.MatchString(l) {
			return true
		}
	}
	return false
}

// reInitDecl は `static const struct ops x = {` / `SSL_METHOD meth[] = {` の型と名前。
var reInitDecl = regexp.MustCompile(`((?:struct|union)\s+[A-Za-z_]\w*|[A-Za-z_]\w*)\s*\**\s*([A-Za-z_]\w*)\s*(?:\[[^\]]*\]\s*)*=\s*\{?\s*$`)

// siteOwner はメンバーに入れている行の、メンバーの持ち主の型を返す（分からなければ空）。
// 表の初期化子なら表の宣言の型、代入なら左辺の式の型。辿った型が本当にそのメンバーを
// 持つかを確かめ、持たなければ空にする（入れ子の初期化子で外側の型を拾ったときなど）。
func (e *Engine) siteOwner(s search.CallSite, member string, reOwnerExpr *regexp.Regexp, declOwner map[string]string) string {
	owner := ""
	// 代入（`p->read = f`、`lo.read = f`）なら左辺の式の型。表の初期化子は下で宣言から読む
	if m := reOwnerExpr.FindStringSubmatch(s.Text); m != nil && !s.Table {
		if chain := splitChain(m[1]); chain != nil {
			if o, ok, _ := e.chainStruct(s.File, s.CallLine, chain); ok {
				owner = o
			}
		}
	} else if s.Table || s.Func == "" {
		// 表の初期化子。名前の取れない表（`DEFINE_SCHED_CLASS(fair) = {` のようにマクロで
		// 宣言）は、宣言の行を上へ探し、マクロを展開して型を読む
		decl := siteTableLine(s)
		key := s.File + ":" + strconv.Itoa(decl) + ":" + member
		if o, seen := declOwner[key]; seen {
			owner = o
		} else {
			if decl > 0 {
				if o, _ := e.tableDecl(s.File, decl); o != "" {
					// 入れ子の初期化子（`.ops = { .read = f }`）なら、内側のメンバーの型
					owner = e.memberHolder(o, member)
				}
			}
			declOwner[key] = owner
		}
	}
	if owner == "" {
		// 型を辿れなくても、そのメンバーの名前を持つ struct がツリーに 1 つならそれ
		// （callers が表の行に使うのと同じ決め方）
		return e.uniqueOwner(member)
	}
	_, members, ok := search.StructMembers(e.Root, owner)
	if !ok {
		return owner
	}
	for _, m := range members {
		if m.Name == member {
			return owner
		}
	}
	return ""
}
