package search

import (
	"testing"
)

func TestEvalDefineExpr(t *testing.T) {
	defs := map[string]string{
		"FATAL":   "64",
		"MALLOC":  "(1|FATAL)",
		"MASK":    "0xff",
		"BIG":     "0xFFFFFFFFFFFFFFFF",
		"SUFFIX":  "16UL",
		"UFLAG":   "0x80000BFFU",
		"LOOP_A":  "LOOP_B",
		"LOOP_B":  "LOOP_A",
		"DIAMOND": "(HI|LO)",
		"HI":      "(BASE<<4)",
		"LO":      "BASE",
		"BASE":    "3",
	}
	resolve := func(name string) (string, bool) {
		e, ok := defs[name]
		return e, ok
	}

	cases := []struct {
		expr string
		want int64
		ok   bool
	}{
		{"1|64", 65, true},
		{"(2 | FATAL)", 66, true},
		{"1|2<<3", 17, true},                 // << は | より強い
		{"2+3*4", 14, true},                  // * は + より強い
		{"(2+3)*4", 20, true},                // 括弧が勝つ
		{"1<<4|1<<2", 20, true},              // シフト同士の OR
		{"0x10 + 010", 24, true},             // 16進と8進
		{"1<<2+3", 32, true},                 // シフトは加算より弱い（C準拠）
		{"SUFFIX", 16, true},                 // UL 接尾辞（正の値のままなら U でも一致）
		{"UFLAG", 2147486719, true},          // openssl の SSL_OP 系フラグの形
		{"0xffffffffU >> 8", 0xffffff, true}, // 左辺が非負なら論理/算術シフトは一致
		{"~0", -1, true},                     // 単項 NOT（符号付き int の C と一致）
		{"~~0", 0, true},                     // 単項の重ね掛け
		{"- -1", 1, true},
		{"-FATAL", -64, true}, // 単項マイナス + 解決
		{"MALLOC", 65, true},  // 識別子の入れ子解決
		{"MASK & 0x0f", 15, true},
		{"0x1FL", 31, true},      // 16進 + L 接尾辞
		{"100 / 7 % 5", 4, true}, // 左結合
		{"-7 / 2", -3, true},     // 符号付き除算はゼロ方向切り捨てで C と一致
		{"DIAMOND", 51, true},    // 同じ識別子を2経路から参照（循環ではない）
		{"BIG", 0, false},        // int64 に収まらない値は幅の解釈が要るので対象外
		// u 付きは unsigned int（32 ビット）。~ や - や負に落ちる演算はその幅で回り込む
		{"~16U", 4294967279, true},
		{"-1U", 4294967295, true},
		{"1U - 2", 4294967295, true},
		{"~0UL", 0, false},    // 64 ビットの符号なしの上半分は int64 で表せない
		{"-1 >> 1", 0, false}, // 負値の >> は処理系依存
		{"LOOP_A", 0, false},  // 循環定義
		{"UNKNOWN", 0, false}, // 解決不能
		{"1/0", 0, false},     // ゼロ除算
		{"1%0", 0, false},
		{"1<<64", 0, false},       // シフト範囲外
		{"1 ? 2 : 3", 0, false},   // 三項演算子は対象外
		{"1 < 2", 0, false},       // 比較は対象外
		{"1 || 0", 0, false},      // 論理演算は対象外
		{"FOO(1)", 0, false},      // 関数形式マクロの呼び出し
		{"sizeof(int)", 0, false}, // sizeof も識別子+( で落ちる
		{"1.5", 0, false},         // 浮動小数
		{"089", 0, false},         // 不正な8進
		{"1_000", 0, false},       // Go にしかない数字区切り
		{"0o17", 0, false},        // Go にしかない8進表記
		{"'a'", 0, false},         // 文字リテラル
		{"\"str\"", 0, false},     // 文字列
		{"(1", 0, false},          // 括弧不整合
		{"1 2", 0, false},         // 演算子なしで値が並ぶ
		{"", 0, false},
	}
	for _, c := range cases {
		got, ok := evalDefineExpr(c.expr, resolve)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("evalDefineExpr(%q) = (%d, %v), want (%d, %v)", c.expr, got, ok, c.want, c.ok)
		}
	}
}

// 整数リテラルは C と同じ型（int は 32 ビット、u 付きは unsigned int、l / ll は 64 ビット）
// で計算する。符号付きのあふれや幅以上のシフトは未定義なので値を出さない。
func TestEvalDefineExprCIntSemantics(t *testing.T) {
	resolve := func(string) (string, bool) { return "", false }
	for _, c := range []struct {
		expr string
		want int64
		ok   bool
	}{
		{"(1 << 31)", 0, false},          // int のあふれ
		{"(1u << 31)", 2147483648, true}, // unsigned int なら収まる
		{"(0xFFFFFFFFu + 1)", 0, true},   // unsigned int は回り込む
		{"(0xFFFFFFFF + 1)", 0, true},    // int に収まらない16進は unsigned int
		{"(1u << 32)", 0, false},         // 幅以上のシフト
		{"(1 << 40)", 0, false},          // 同上
		{"(1L << 40)", 1099511627776, true},
		{"(1ULL << 40)", 1099511627776, true},
		{"(1ULL << 63)", 0, false},           // int64 で表せない
		{"2147483647 + 1", 0, false},         // int のあふれ
		{"2147483648 + 1", 2147483649, true}, // int に収まらない10進は long
		{"-2147483648", -2147483648, true},
		{"0x7fffffff * 2", 0, false},
		{"-1 / 2u", 2147483647, true}, // -1 は unsigned int に変換される
		{"(1 << 30) + (1 << 30)", 0, false},
		{"0x80000000 >> 31", 1, true},
		{"-(-2147483647 - 1)", 0, false}, // INT_MIN の符号反転はあふれ
		{"1 << -1", 0, false},
	} {
		got, ok := evalDefineExpr(c.expr, resolve)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("evalDefineExpr(%q) = (%d, %v), want (%d, %v)", c.expr, got, ok, c.want, c.ok)
		}
	}
}

func TestDefineReplacement(t *testing.T) {
	cases := []struct {
		name string
		body string
		def  string // 探す名前
		want string
		ok   bool
	}{
		{"単純", "#define FATAL 64", "FATAL", "64", true},
		{"式", "# define ERR (2|FATAL)", "ERR", "(2|FATAL)", true},
		{"先頭コメント付き本文", "/* fatal error */\n#define ERR (1|64)", "ERR", "(1|64)", true},
		{"行末コメント除去", "#define ERR 64 /* mask */", "ERR", "64", true},
		{"継続行の連結", "#define ERR (1| \\\n    64)", "ERR", "(1| 64)", true},
		{"関数形式は拒否", "#define F(x) ((x)|1)", "F", "", false},
		{"名前と ( の間の空白は置換部", "#define A (64)", "A", "(64)", true},
		{"名前不一致は拒否", "#define OTHER 64", "ERR", "", false},
		{"置換部なし", "#define FLAG", "FLAG", "", false},
		{"式の途中のコメント", "#define A (1|/*x*/2)", "A", "(1|2)", true},
		// 直前コメントにコメントアウトされた旧定義が残っている形。状態なしで
		// 走査すると旧定義 (1|32) を拾って誤値になる
		{"コメント内の旧定義を無視",
			"/* Formerly:\n#define ERR_MASK (1|32)\n   now stricter */\n#define ERR_MASK (1|64)",
			"ERR_MASK", "(1|64)", true},
		{"未終端コメントは拒否", "#define A 1|2 /* comment", "A", "", false},
		{"継続行で閉じないコメントも拒否", "#define A (1| \\\n2 /* c \\\n) */", "A", "", false},
	}
	for _, c := range cases {
		got, ok := defineReplacement(c.body, c.def)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: defineReplacement = (%q, %v), want (%q, %v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

// マクロの値の解決: 別名連鎖ごしに値が決まり、決まらない名前は結果に出ない
func TestEvalMacroValues(t *testing.T) {
	requireRg(t)
	dir := t.TempDir()
	write(t, dir+"/defs.h",
		"#define FATAL 64\n"+
			"#define MALLOC (1|FATAL)\n"+
			"#define FN(x) ((x)|1)\n"+
			"#define DUP 1\n")
	write(t, dir+"/other.h",
		"#define DUP 2\n")

	got := EvalMacroValues(t.Context(), []string{"FATAL", "MALLOC", "FN", "DUP", "NOPE"}, dir, "")
	if got["FATAL"] != "64" || got["MALLOC"] != "65" {
		t.Errorf("解決値が違う: %v", got)
	}
	for _, bad := range []string{"FN", "DUP", "NOPE"} {
		if _, ok := got[bad]; ok {
			t.Errorf("%s は決められないはずなのに値が出た: %v", bad, got)
		}
	}

	// 途中で解決した中間の名前も返る（MALLOC の導出に使った FATAL）
	got = EvalMacroValues(t.Context(), []string{"MALLOC"}, dir, "")
	if got["MALLOC"] != "65" || got["FATAL"] != "64" {
		t.Errorf("中間の名前が返らない: %v", got)
	}
}

// enum メンバも識別子として解決できる（暗黙の連番と = 指定の両方）
func TestEvalMacroValuesEnum(t *testing.T) {
	requireRg(t)
	dir := t.TempDir()
	write(t, dir+"/color.h",
		"enum color {\n"+
			"    RED,\n"+
			"    GREEN = 5,\n"+
			"    BLUE,\n"+
			"};\n"+
			"#define AFTER_BLUE (BLUE|8)\n")
	write(t, dir+"/dup.h",
		"enum other {\n"+
			"    DUP_E = 1,\n"+
			"};\n")
	write(t, dir+"/dup2.h",
		"enum other2 {\n"+
			"    DUP_E = 2,\n"+
			"};\n")

	got := EvalMacroValues(t.Context(), []string{"RED", "GREEN", "BLUE", "AFTER_BLUE", "DUP_E"}, dir, "")
	if got["RED"] != "0" || got["GREEN"] != "5" || got["BLUE"] != "6" {
		t.Errorf("enum の解決値が違う: %v", got)
	}
	// #define の置換部から enum メンバを参照しても解決できる
	if got["AFTER_BLUE"] != "14" {
		t.Errorf("AFTER_BLUE = %q, want 14 (6|8)", got["AFTER_BLUE"])
	}
	// 同名 enum が別の値で複数定義されているときは決めない
	if _, ok := got["DUP_E"]; ok {
		t.Errorf("値が食い違う enum を解決してしまった: %v", got)
	}
}

// 整数の型へのキャストは読み飛ばす。ポインタへのキャストと、型でない名前を括弧で
// 囲んだだけのもの（変数かもしれない）は読まない。
func TestEvalSkipsIntegerCasts(t *testing.T) {
	defs := map[string]string{"len": "3"}
	types := map[string]bool{"Size": true, "uint32": true, "uint32_t": true, "u8": true, "int8_t": true, "CommandId": true, "u16": true}
	st := &evalState{
		resolve: func(n string) (string, bool) { v, ok := defs[n]; return v, ok },
		cache:   map[string]evalVal{}, seen: map[string]bool{},
		isType: func(n string) bool { return types[n] || castTypeWords[n] },
	}
	for _, c := range []struct {
		expr string
		want int64
		ok   bool
	}{
		{"((Size) 0x3fffffff)", 0x3fffffff, true},
		{"(unsigned long) 1 << 4", 16, true},
		{"(uint32) -1 + 2", 1, true},
		{"((char *) 0)", 0, false},
		{"(len) - 1", 2, true}, // len は型ではない: 括弧で囲んだ値として読む
		// 幅の分かる符号なしの型は、その幅で切る
		{"(~(uint32_t)0)", 4294967295, true},
		{"((uint32_t)-1)", 4294967295, true},
		{"((u8)0x1ff)", 255, true},
		{"((int8_t)200)", 0, false},
		// unsigned char / short は 8 / 16 ビット。int より狭い型は int に格上げされる
		{"((unsigned char)0x1ff)", 255, true},
		{"((unsigned short)-1)", 65535, true},
		{"(~(u8)0)", -1, true},
		{"((u8)200 + (u8)100)", 300, true},
		{"((u16)1 << 16)", 65536, true},
		// 符号付きの型へのキャストは、中の符号なしの印を外す
		{"(-(int)(u8)5)", -5, true},
		{"((int)(uint8_t)200 - 201)", -1, true},
		// 幅の分からない typedef の負の値と ~ は、答えが幅で変わるので出さない
		{"(~(CommandId)0)", 0, false},
		{"((Size)-1)", 0, false},
	} {
		v, ok := st.eval(c.expr)
		if ok != c.ok || (ok && v.n != c.want) {
			t.Errorf("%s: got %d %v, want %d %v", c.expr, v.n, ok, c.want, c.ok)
		}
	}
}
