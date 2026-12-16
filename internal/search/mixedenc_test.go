package search

import (
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
)

func encSJIS(t *testing.T, s string) string {
	t.Helper()
	out, err := japanese.ShiftJIS.NewEncoder().String(s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func encEUC(t *testing.T, s string) string {
	t.Helper()
	out, err := japanese.EUCJP.NewEncoder().String(s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// UTF-8 の行と Shift-JIS / EUC-JP の行が混ざったファイルは、行ごとに読む。全体を 1 つの
// 符号化で読むと、少ない側の 1 行のために残りが全部化ける
func TestToUTF8MixedLines(t *testing.T) {
	const a, b = "/* 受信したデータを解析する */\r\n", "\t/* 古い処理のコメント */\n"
	for _, tt := range []struct{ name, in, want string }{
		{"mostly utf-8, one sjis line", strings.Repeat(a, 20) + encSJIS(t, b), strings.Repeat(a, 20) + b},
		{"mostly sjis, one utf-8 line", strings.Repeat(encSJIS(t, a), 20) + b, strings.Repeat(a, 20) + b},
		{"mostly utf-8, one euc-jp line", strings.Repeat(a, 20) + encEUC(t, b), strings.Repeat(a, 20) + b},
		{"mostly euc-jp, one utf-8 line", strings.Repeat(encEUC(t, a), 20) + b, strings.Repeat(a, 20) + b},
		{"no newline at the end", a + encSJIS(t, "/* 末尾 */"), a + "/* 末尾 */"},
		{"two-byte utf-8 follows the majority", strings.Repeat(a, 3) + "/* é */\n" + encSJIS(t, b), strings.Repeat(a, 3) + "/* é */\n" + b},
		// 途中で切れた UTF-8 の文字は、その文字だけが壊れる
		{"cut utf-8 character", a + "/* 受信処理\xe3\x81 */\n", a + "/* 受信処理\xe3\x81 */\n"},
	} {
		if got := string(toUTF8([]byte(tt.in))); got != tt.want {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, got, tt.want)
		}
	}
}

// 混ざっていないファイルの読み方は変わらない（半角カナは UTF-8 の 2 バイト文字と紛れる）
func TestToUTF8PureLegacyUnchanged(t *testing.T) {
	const s = "/* ﾃｽﾄ ﾃｱ 表示ソース能力 */\n/* ﾃｱ */\n/* extern の宣言、違う経路を集める。 */\nint f(void);\n/* 終了 */\n"
	if got := string(toUTF8([]byte(encSJIS(t, s)))); got != s {
		t.Errorf("sjis: got %q, want %q", got, s)
	}
	const e = "/* 日本語の説明 */\n/* extern の宣言、違う経路を集める。 */\nint f(void);\n/* 終了 */\n"
	if got := string(toUTF8([]byte(encEUC(t, e)))); got != e {
		t.Errorf("euc-jp: got %q, want %q", got, e)
	}
}
