package engine

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 構造体の配置（各メンバーのオフセットと大きさ）の見積もり。
//
// コンパイラを使わず、宣言の字面と索引の typedef から、選んだ ABI の自然な整列で並べる。
// 見積もりであって、コンパイラの答えではない。大きさの分からないメンバー（マクロが作る
// メンバー、索引に無い型、値の決まらない配列の大きさ）に当たったら、そこで止めて理由を
// 言う。先を推し量って数字を出すと、外れたときに黙って嘘をつく。
//
// 読むもの: 基本の型・ポインタ・enum（int の大きさ）・入れ子の struct / union・配列・
// ビットフィールド・__attribute__((packed)) と aligned(N)。#pragma pack は読まない
// （見えたら注記する）。#if の中のメンバーは、各 #if の最初の枝が生きているとみなす
// （#else / #elif の枝のメンバーは数えない）。

// abiSpec は型の大きさと整列の決まり。
type abiSpec struct {
	Name       string
	Long       int64 // long
	Ptr        int64 // ポインタ
	LongDouble int64
	LDAlign    int64
	Align8     int64 // 8 バイトの型（long long、double、int64_t）の構造体の中での整列
	// MSBitfields は MSVC のビットフィールドの詰め方（型の大きさが変わると新しい単位を始める）
	MSBitfields bool
}

var abis = map[string]abiSpec{
	// x86-64 / AArch64 の Linux・macOS など
	"lp64": {Name: "lp64", Long: 8, Ptr: 8, LongDouble: 16, LDAlign: 16, Align8: 8},
	// i386 の System V（8 バイトの型も 4 に揃える）
	"ilp32": {Name: "ilp32", Long: 4, Ptr: 4, LongDouble: 12, LDAlign: 4, Align8: 4},
	// 64 ビットの Windows（long は 4、long double は double と同じ）
	"llp64": {Name: "llp64", Long: 4, Ptr: 8, LongDouble: 8, LDAlign: 8, Align8: 8, MSBitfields: true},
}

// sized は型 1 つの大きさと整列。why が空でなければ大きさが分からない（その理由）。
type sized struct {
	size, align int64
	why         string
}

func unknownSize(why string) sized { return sized{why: why} }

// layoutEnv は名前の付いた型を引く口。テストでは索引の代わりに表を渡す。
type layoutEnv struct {
	abi abiSpec
	// typedef は typedef 名の実体の型の文字列（"struct X *"、"unsigned int"）
	typedef func(name string) (string, bool)
	// body は struct / union のタグ名の本体
	body func(tag string) (*search.StructBody, bool)
	// eval は配列の大きさ・ビット幅・整列の式の値。flexible は大きさの無い末尾の配列
	// （空の式、空に置き換わるマクロ）
	eval func(expr string) (v int64, flexible, ok bool)

	// skip は配置に数えないメンバー（#else の枝）。nil なら全部数える
	skip func(b *search.StructBody, m search.BodyMember) bool
	// ambiguous は中身の違う定義が複数あった型、pragma は #pragma pack を見たこと
	ambiguous []string
	pragma    bool

	depth int
	busy  map[string]bool
	cache map[string]sized
}

const layoutMaxDepth = 12

// typeQualWords は大きさに関わらない語（修飾子と、Linux の sparse の注釈）。
var typeQualWords = map[string]bool{
	"const": true, "volatile": true, "register": true, "static": true, "extern": true,
	"restrict": true, "__restrict": true, "__restrict__": true, "mutable": true, "inline": true,
	"__rcu": true, "__user": true, "__iomem": true, "__percpu": true, "__force": true,
	"__private": true, "__kernel": true, "__safe": true, "__nocast": true, "__must_check": true,
	"__extension__": true, "_Atomic": true,
}

// fixedTypes は幅の決まった型（ABI で変わらないもの）。索引の typedef より先に見る。
var fixedTypes = map[string]int64{
	"int8_t": 1, "uint8_t": 1, "int16_t": 2, "uint16_t": 2, "int32_t": 4, "uint32_t": 4,
	"int64_t": 8, "uint64_t": 8, "_Bool": 1, "bool": 1, "wchar_t": 4, "char16_t": 2, "char32_t": 4,
	"float": 4, "double": 8,
	// Linux の幅の決まった型（ツリーの typedef は設定ごとに何通りもあり、最初に見つかった
	// ものが別の部品の定義のことがある）
	"u8": 1, "s8": 1, "__u8": 1, "__s8": 1, "u16": 2, "s16": 2, "__u16": 2, "__s16": 2,
	"u32": 4, "s32": 4, "__u32": 4, "__s32": 4, "u64": 8, "s64": 8, "__u64": 8, "__s64": 8,
	"__le16": 2, "__be16": 2, "__le32": 4, "__be32": 4, "__le64": 8, "__be64": 8,
	"__wsum": 4, "__sum16": 2,
}

// ptrSizedTypes はポインタの大きさの整数型。
var ptrSizedTypes = map[string]bool{
	"size_t": true, "ssize_t": true, "ptrdiff_t": true, "intptr_t": true, "uintptr_t": true,
}

// basicSize は C の基本の型（`unsigned long`、`char`、`long double`）の大きさ。
func (env *layoutEnv) basicSize(words []string) (sized, bool) {
	if len(words) == 1 {
		w := words[0]
		if n, ok := fixedTypes[w]; ok {
			al := n
			if n == 8 {
				al = env.abi.Align8
			}
			if w == "wchar_t" && env.abi.MSBitfields {
				n, al = 2, 2 // Windows の wchar_t は 2 バイト
			}
			return sized{size: n, align: al}, true
		}
		if ptrSizedTypes[w] {
			return sized{size: env.abi.Ptr, align: env.abi.Ptr}, true
		}
	}
	longs, base, sign := 0, "", false
	for _, w := range words {
		switch w {
		case "long":
			longs++
		case "short", "char", "int", "float", "double", "void", "_Bool":
			if base != "" && !(base == "int" || w == "int") {
				return sized{}, false
			}
			if base == "" || base == "int" {
				base = w
			}
		case "signed", "unsigned", "__signed__", "__unsigned__":
			sign = true
		default:
			return sized{}, false
		}
	}
	switch {
	case base == "double" && longs == 1:
		return sized{size: env.abi.LongDouble, align: env.abi.LDAlign}, true
	case base == "double":
		return sized{size: 8, align: env.abi.Align8}, true
	case base == "float":
		return sized{size: 4, align: 4}, true
	case base == "char":
		return sized{size: 1, align: 1}, true
	case base == "_Bool":
		return sized{size: 1, align: 1}, true
	case base == "short":
		return sized{size: 2, align: 2}, true
	case base == "void":
		return unknownSize("void has no size"), true
	case longs >= 2:
		return sized{size: 8, align: env.abi.Align8}, true
	case longs == 1:
		al := env.abi.Long
		if al == 8 {
			al = env.abi.Align8
		}
		return sized{size: env.abi.Long, align: al}, true
	case base == "int" || sign:
		return sized{size: 4, align: 4}, true
	}
	return sized{}, false
}

var reTypedefArray = regexp.MustCompile(`^(.*?)\s*((?:\[[^\]]*\]\s*)+)$`)

// typeSize は宣言子を除いた型（ポインタでも配列でもない）の大きさ。
func (env *layoutEnv) typeSize(typ string) sized {
	words := strings.Fields(strings.NewReplacer("(", " ( ", ")", " ) ").Replace(typ))
	kept := words[:0:0]
	for _, w := range words {
		if !typeQualWords[w] {
			kept = append(kept, w)
		}
	}
	words = kept
	if len(words) == 0 {
		return unknownSize("no type")
	}
	if words[0] == "struct" || words[0] == "union" {
		if len(words) != 2 {
			return unknownSize("cannot read the type '" + typ + "'")
		}
		return env.namedBody(words[1])
	}
	if words[0] == "enum" {
		// enum は int の大きさ（値が int に収まる限り。GCC の packed enum は見ない）
		return sized{size: 4, align: 4}
	}
	if s, ok := env.basicSize(words); ok {
		return s
	}
	if len(words) != 1 {
		return unknownSize("cannot read the type '" + typ + "' (a macro may build it)")
	}
	return env.typedefSize(words[0])
}

// typedefSize は typedef 名を実体の型まで辿って大きさを出す。
func (env *layoutEnv) typedefSize(name string) sized {
	key := "t:" + name
	if s, ok := env.cache[key]; ok {
		return s
	}
	if env.busy[key] || env.depth >= layoutMaxDepth {
		return unknownSize("the type '" + name + "' refers to itself")
	}
	target, ok := env.typedef(name)
	if !ok {
		// `typedef struct X {...} ATTR X;` の typedef を索引が取りこぼすことがある（属性の
		// マクロが } と名前の間にある）。同じ名前の struct があればそれ
		if _, isStruct := env.body(name); isStruct {
			return env.namedBody(name)
		}
		return unknownSize("the type '" + name + "' is not in the index")
	}
	env.busy[key] = true
	env.depth++
	s := env.declSize(target)
	env.depth--
	delete(env.busy, key)
	if s.why != "" && !strings.Contains(s.why, "'"+name+"'") {
		s.why = name + ": " + s.why
	}
	env.cache[key] = s
	return s
}

// declSize は typedef の実体の文字列（`struct X *`、`int (*)(int)`、`char [64]`）の大きさ。
func (env *layoutEnv) declSize(t string) sized {
	t = strings.TrimSpace(t)
	if strings.Contains(t, "(*") || strings.Contains(t, "( *") {
		return sized{size: env.abi.Ptr, align: env.abi.Ptr} // 関数ポインタ
	}
	if strings.Contains(t, "(") && strings.HasSuffix(t, ")") {
		return unknownSize("a function type has no size")
	}
	count := int64(1)
	if m := reTypedefArray.FindStringSubmatch(t); m != nil {
		for _, d := range search.ArrayDimsOf(m[2]) {
			v, flex, ok := env.value(d)
			if !ok {
				return unknownSize("the array size '" + d + "' has no known value")
			}
			if flex {
				v = 0
			}
			count *= v
		}
		t = m[1]
	}
	if strings.HasSuffix(t, "*") {
		return sized{size: env.abi.Ptr * count, align: env.abi.Ptr}
	}
	s := env.typeSize(t)
	if s.why == "" {
		s.size *= count
	}
	return s
}

var reSizeof = regexp.MustCompile(`\bsizeof\s*\(\s*([^()]*?)\s*\)`)

// value は配列の大きさ・ビット幅・整列の式の値。`sizeof(long)`、`sizeof(struct x)` は
// この ABI での大きさに置き換えてから計算する（Linux の __aligned(sizeof(long))）。
func (env *layoutEnv) value(expr string) (int64, bool, bool) {
	if strings.Contains(expr, "sizeof") {
		failed := false
		expr = reSizeof.ReplaceAllStringFunc(expr, func(m string) string {
			inner := reSizeof.FindStringSubmatch(m)[1]
			s := env.declSize(inner)
			if s.why != "" {
				failed = true
				return m
			}
			return strconv.FormatInt(s.size, 10)
		})
		if failed {
			return 0, false, false
		}
	}
	return env.eval(expr)
}

// namedBody はタグ名の struct / union の大きさを、その本体から出す。
func (env *layoutEnv) namedBody(tag string) sized {
	key := "s:" + tag
	if s, ok := env.cache[key]; ok {
		return s
	}
	if env.busy[key] || env.depth >= layoutMaxDepth {
		return unknownSize("struct " + tag + " contains itself")
	}
	b, ok := env.body(tag)
	if !ok {
		return unknownSize("the body of struct " + tag + " is not in the index")
	}
	env.busy[key] = true
	env.depth++
	bl := env.layoutBody(b, env.skip)
	env.depth--
	delete(env.busy, key)
	s := sized{size: bl.size, align: bl.align, why: bl.stopped}
	if s.why != "" {
		s.why = "struct " + tag + ": " + s.why
	}
	env.cache[key] = s
	return s
}

// slot は本体の中のメンバー 1 つの置き場所（b.Members と同じ並び）。
type slot struct {
	skip   bool  // 数えない（#else の枝）
	known  bool  // 置き場所が決まった
	bitOff int64 // 本体の先頭からのビット位置
	size   int64 // バイト（ビットフィールドは型の大きさ）
	width  int64 // ビットフィールドの幅（-1 はビットフィールドでない）
	align  int64
	nested *bodyLayout
	// rel は、前に大きさの分からないメンバー rel があり、bitOff がその終わりからの位置であること
	rel string
}

// bodyLayout は本体 1 つの配置。stopped が空でなければ途中で止めた（その理由）。
type bodyLayout struct {
	size, align int64
	slots       []slot
	stopped     string
}

func roundUp(n, a int64) int64 {
	if a <= 1 {
		return n
	}
	return (n + a - 1) / a * a
}

// memberSize はメンバー 1 つの要素の大きさ（配列なら 1 要素）と要素の数。
func (env *layoutEnv) memberSize(m search.BodyMember) (s sized, count int64, nested *bodyLayout) {
	count = 1
	for _, d := range m.Array {
		v, flex, ok := env.value(d)
		if !ok {
			return unknownSize("the array size '" + d + "' has no known value"), 0, nil
		}
		if flex {
			v = 0
		}
		count *= v
	}
	switch {
	case m.Macro:
		return unknownSize("a macro builds this member: " + clipText(m.Text, 60)), 0, nil
	case m.FuncPtr || m.Ptr > 0:
		s = sized{size: env.abi.Ptr, align: env.abi.Ptr}
		if m.Nested != nil {
			// `struct { ... } *p;` の中身も並べる（大きさには効かない）
			bl := env.layoutBody(m.Nested, env.skip)
			nested = &bl
		}
	case m.Nested != nil:
		bl := env.layoutBody(m.Nested, env.skip)
		nested = &bl
		s = sized{size: bl.size, align: bl.align, why: bl.stopped}
	default:
		s = env.typeSize(m.Type)
	}
	return s, count, nested
}

// layoutBody は本体のメンバーを並べる。skip が true を返すメンバーは数えない。
func (env *layoutEnv) layoutBody(b *search.StructBody, skip func(*search.StructBody, search.BodyMember) bool) bodyLayout {
	bl := bodyLayout{align: 1, slots: make([]slot, len(b.Members))}
	union := b.Kind == "union"
	var pos, maxBits int64 // ビット
	// MSVC のビットフィールドの単位（開いていなければ unitSize は 0）
	var unitStart, unitSize int64
	closeUnit := func() {
		if unitSize > 0 {
			pos = unitStart + unitSize*8
			unitSize = 0
		}
	}
	// 大きさや整列の分からないメンバーがあっても、止めずに後ろを並べ続ける。その後ろの
	// 位置は、そのメンバーの終わりからの相対（終わりは後ろのどのメンバーの整列にも合うと仮定）
	relTo := ""
	goRelative := func(m search.BodyMember, why string) {
		if bl.stopped == "" {
			bl.stopped = memberLabel(m) + ": " + why
		}
		relTo = memberLabel(m)
		pos, maxBits, unitSize = 0, 0, 0
	}
	for i, m := range b.Members {
		sl := &bl.slots[i]
		sl.width = -1
		if skip != nil && skip(b, m) {
			sl.skip = true
			continue
		}
		s, count, nested := env.memberSize(m)
		sl.nested = nested
		sl.rel = relTo
		if s.why != "" {
			goRelative(m, s.why)
			continue
		}
		align := s.align
		if m.Packed || b.Packed {
			align = 1
		}
		if m.Aligned != "" {
			a, _, ok := env.value(m.Aligned)
			if !ok || a <= 0 {
				goRelative(m, "the alignment '"+m.Aligned+"' has no known value")
				continue
			}
			if a > align {
				align = a
			}
		}
		if union {
			pos = 0
		}
		if m.Bits != "" {
			w, _, ok := env.value(m.Bits)
			if !ok || w < 0 {
				goRelative(m, "the bit width '"+m.Bits+"' has no known value")
				continue
			}
			unitBits := s.size * 8
			if env.abi.MSBitfields {
				if w == 0 || unitSize != s.size || pos+w > unitStart+unitSize*8 {
					closeUnit()
					if w == 0 {
						sl.known, sl.bitOff, sl.size, sl.width, sl.align = true, pos, s.size, 0, align
						continue
					}
					pos = roundUp(pos, align*8)
					unitStart, unitSize = pos, s.size
				}
			} else {
				if w == 0 {
					pos = roundUp(pos, s.align*8)
					sl.known, sl.bitOff, sl.size, sl.width, sl.align = true, pos, s.size, 0, align
					continue
				}
				// 型の整列の単位をまたぐなら次の単位へ（packed ならまたいでよい）
				if !(m.Packed || b.Packed) && pos%(s.align*8)+w > unitBits {
					pos = roundUp(pos, s.align*8)
				}
			}
			sl.known, sl.bitOff, sl.size, sl.width, sl.align = true, pos, s.size, w, align
			pos += w
			if m.Name != "" || env.abi.MSBitfields {
				// System V では名前の無いビットフィールドは構造体の整列に効かない
				bl.align = max(bl.align, align)
			}
		} else {
			closeUnit()
			pos = roundUp(pos, align*8)
			sl.known, sl.bitOff, sl.size, sl.align = true, pos, s.size*count, align
			pos += s.size * count * 8
			bl.align = max(bl.align, align)
		}
		maxBits = max(maxBits, pos)
	}
	if bl.stopped != "" {
		return bl
	}
	closeUnit()
	maxBits = max(maxBits, pos)
	if b.Aligned != "" {
		if a, _, ok := env.value(b.Aligned); ok && a > bl.align {
			bl.align = a
		} else if !ok {
			bl.stopped = "the alignment '" + b.Aligned + "' of the type has no known value"
			return bl
		}
	}
	if b.Packed && b.Aligned == "" {
		bl.align = 1
	}
	bl.size = roundUp((maxBits+7)/8, bl.align)
	return bl
}

func memberLabel(m search.BodyMember) string {
	if m.Name != "" {
		return m.Name
	}
	if m.Nested != nil {
		return "(unnamed " + m.Nested.Kind + ")"
	}
	return "(unnamed)"
}

// parseABI は --abi の名前を決まりにする（空なら lp64）。
func parseABI(name string) (abiSpec, bool) {
	if name == "" {
		name = "lp64"
	}
	a, ok := abis[strings.ToLower(name)]
	return a, ok
}

// evalInt は整数の字面だけを読む（テストと、索引を引く前の近道）。
func evalInt(expr string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(expr), 0, 64)
	return n, err == nil
}
