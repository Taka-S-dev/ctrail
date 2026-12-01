package search

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testProfile(t *testing.T) *Profile {
	t.Helper()
	p := NewProfile()
	p.Define("A", "1")
	p.Define("ZERO", "0")
	p.Define("VER", "3")
	p.Define("ALIAS", "VER")
	p.Undef("OFF")
	return p
}

// 書かれていない名前は分からないまま。&& / || は片方で決まれば決まる。
func TestEvalExprThreeValued(t *testing.T) {
	p := testProfile(t)
	tests := []struct {
		expr  string
		want  Tri
		names string
	}{
		{"A", TriTrue, "A"},
		{"ZERO", TriFalse, "ZERO"},
		{"OFF", TriFalse, "OFF"},
		{"defined(OFF)", TriFalse, "OFF"},
		{"defined ZERO", TriTrue, "ZERO"},
		{"U", TriUnknown, "U"},
		{"defined(U)", TriUnknown, "U"},
		{"!defined(U)", TriUnknown, "U"},
		{"A && U", TriUnknown, "U"},
		{"OFF && U", TriFalse, "OFF"},
		{"U && OFF", TriFalse, "OFF"},
		{"A || U", TriTrue, "A"},
		{"U || A", TriTrue, "A"},
		{"OFF || U", TriUnknown, "U"},
		{"VER >= 2 && VER < 4", TriTrue, "VER"},
		{"ALIAS == 3", TriTrue, "ALIAS"},
		{"(VER << 1) == 6", TriTrue, "VER"},
		{"VER > 0x10", TriFalse, "VER"},
		{"U ? 1 : 1", TriTrue, ""},
		{"A ? U : 0", TriUnknown, "U"},
		{"FOO(1)", TriUnknown, "FOO"},
		{"__has_include(<x.h>) && OFF", TriFalse, "OFF"},
		{"10UL > 9", TriTrue, ""},
		{"A &&", TriUnknown, ""},
	}
	for _, tt := range tests {
		got := p.EvalExpr(tt.expr)
		if got.State != tt.want || strings.Join(got.Names, " ") != tt.names {
			t.Errorf("EvalExpr(%q) = %v %v, want %v [%s]", tt.expr, got.State, got.Names, tt.want, tt.names)
		}
	}
}

// .config の y / m / n と文字列・数。m は CONFIG_X_MODULE になる（autoconf.h と同じ）。
func TestKconfigProfile(t *testing.T) {
	p := NewProfile()
	n, _ := p.loadConfigText("CONFIG_A=y\nCONFIG_B=m\n# CONFIG_C is not set\nCONFIG_S=\"hello\"\nCONFIG_N=42\nCONFIG_H=0x10\n", false)
	if n != 6 {
		t.Fatalf("names read = %d, want 6", n)
	}
	tests := []struct {
		expr string
		want Tri
	}{
		{"defined(CONFIG_A)", TriTrue},
		{"defined(CONFIG_B)", TriFalse},
		{"defined(CONFIG_B_MODULE)", TriTrue},
		{"IS_ENABLED(CONFIG_A)", TriTrue},
		{"IS_ENABLED(CONFIG_B)", TriTrue},
		{"IS_BUILTIN(CONFIG_B)", TriFalse},
		{"IS_MODULE(CONFIG_B)", TriTrue},
		{"IS_ENABLED(CONFIG_C)", TriFalse},
		{"IS_ENABLED(CONFIG_D)", TriUnknown},
		{"IS_REACHABLE(CONFIG_A)", TriTrue},
		{"IS_REACHABLE(CONFIG_B)", TriUnknown}, // MODULE はビルドする単位で決まる
		{"defined(CONFIG_S)", TriTrue},
		{"CONFIG_N > 40", TriTrue},
		{"CONFIG_H == 16", TriTrue},
		{"CONFIG_C", TriFalse},
	}
	for _, tt := range tests {
		if got := p.EvalExpr(tt.expr); got.State != tt.want {
			t.Errorf("EvalExpr(%q) = %v %v, want %v", tt.expr, got.State, got.Names, tt.want)
		}
	}
}

// autoconf の作るヘッダー: #define と `/* #undef X */`。関数形のマクロは名前にしない。
func TestHeaderProfile(t *testing.T) {
	p := NewProfile()
	p.loadConfigText("/* pg_config.h */\n#define HAVE_A 1\n/* #undef HAVE_B */\n#define PG_VERSION \"17\"\n#define SIZEOF_LONG 8 /* bytes */\n#define F(x) x\n#undef HAVE_C\n#define HAVE_D\n", false)
	tests := []struct {
		expr string
		want Tri
	}{
		{"HAVE_A", TriTrue},
		{"defined(HAVE_B)", TriFalse},
		{"HAVE_B", TriFalse},
		{"SIZEOF_LONG == 8", TriTrue},
		{"defined(PG_VERSION)", TriTrue},
		{"defined(F)", TriUnknown},
		{"defined(HAVE_C)", TriFalse},
		{"defined(HAVE_D)", TriTrue},
		{"HAVE_D", TriUnknown}, // 値の無い名前は数として読めない
		{"defined(HAVE_E)", TriUnknown},
	}
	for _, tt := range tests {
		if got := p.EvalExpr(tt.expr); got.State != tt.want {
			t.Errorf("EvalExpr(%q) = %v %v, want %v", tt.expr, got.State, got.Names, tt.want)
		}
	}
}

// ファイルを上から読んだときの行ごとの値: #elif / #else の連なり、インクルードガード、
// ファイルの中の #define、行末の \ でつながる条件。
func TestEvalFileLines(t *testing.T) {
	src := strings.Join([]string{
		"#ifndef X_H",               // 1
		"#define X_H",               // 2
		"#ifdef A",                  // 3
		"a();",                      // 4
		"#elif defined(U)",          // 5
		"u();",                      // 6
		"#else",                     // 7
		"e();",                      // 8
		"#endif",                    // 9
		"#if U",                     // 10
		"x();",                      // 11
		"#elif OFF",                 // 12
		"y();",                      // 13
		"#else",                     // 14
		"z();",                      // 15
		"#endif",                    // 16
		"#define LOCAL 1",           // 17
		"#if LOCAL && \\",           // 18
		"    defined(A)",            // 19
		"l();",                      // 20
		"#endif",                    // 21
		"#if U",                     // 22
		"#define MAYBE 1",           // 23
		"#endif",                    // 24
		"#if defined(MAYBE) || OFF", // 25
		"m();",                      // 26
		"#endif",                    // 27
		"#endif",                    // 28
	}, "\n")
	dir := t.TempDir()
	path := filepath.Join(dir, "x.h")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p := testProfile(t)
	want := map[int]string{
		2:  "true",
		4:  "true A",
		6:  "false A",
		8:  "false A",
		11: "unknown U",
		13: "false OFF",
		15: "unknown U",
		20: "true A LOCAL",
		26: "unknown MAYBE",
	}
	for line, w := range want {
		got, err := p.EvalLine(path, line)
		if err != nil {
			t.Fatal(err)
		}
		s := strings.TrimSpace(got.State.String() + " " + strings.Join(got.Names, " "))
		if s != w {
			t.Errorf("line %d: got %q, want %q", line, s, w)
		}
	}
	if b, ok := p.EvalBranch(path, 12); !ok || b.State != TriFalse {
		t.Errorf("branch at 12 = %v %v, want false", b, ok)
	}
}

// ソースの #define は細工されうる。自分を指す値、互いを指す値、同じ名前を何度も使って
// 指数的に広がる値、深い入れ子は、すぐに分からないで終わる。
func TestEvalExprHostileMacros(t *testing.T) {
	p := NewProfile()
	p.Define("SELF", "SELF + 1")
	p.Define("MA", "MB")
	p.Define("MB", "MA")
	for i := 0; i < 30; i++ {
		p.Define("A"+strconv.Itoa(i), "(A"+strconv.Itoa(i+1)+"+A"+strconv.Itoa(i+1)+"+A"+strconv.Itoa(i+1)+")")
	}
	p.Define("A30", "U")
	deep := strings.Repeat("(", 100000) + "1" + strings.Repeat(")", 100000)
	nots := strings.Repeat("!", 100000) + "1"
	tests := []struct{ name, expr string }{
		{"self", "SELF"},
		{"self in IS_ENABLED", "IS_BUILTIN(SELF)"},
		{"mutual", "MA == 1"},
		{"fan-out", "A0 > 0"},
		{"deep parens", deep},
		{"long not chain", nots},
		{"deep ternary", strings.Repeat("1 ? ", 100000) + "1" + strings.Repeat(" : 0", 100000)},
	}
	for _, tt := range tests {
		start := time.Now()
		got := p.EvalExpr(tt.expr)
		if d := time.Since(start); d > 100*time.Millisecond {
			t.Errorf("%s: took %v", tt.name, d)
		}
		if got.State != TriUnknown {
			t.Errorf("%s: got %v, want unknown", tt.name, got.State)
		}
	}
	// 上限に届かない普通の入れ子は今まで通り決まる
	if got := p.EvalExpr(strings.Repeat("(", 100) + "1" + strings.Repeat(")", 100)); got.State != TriTrue {
		t.Errorf("100 parentheses: got %v, want true", got.State)
	}
}

// 行末の \ でつながる指示が長すぎれば、途中までの式で決めずに分からないにする。
func TestEvalFileLongContinuation(t *testing.T) {
	var b strings.Builder
	b.WriteString("#if A \\\n")
	for i := 0; i < 200; i++ {
		b.WriteString("  && A \\\n")
	}
	b.WriteString("  && OFF\nx();\n#endif\ny();\n")
	path := filepath.Join(t.TempDir(), "long.c")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	p := testProfile(t)
	if got, _ := p.EvalLine(path, 203); got.State != TriUnknown {
		t.Errorf("inside the cut #if: got %v, want unknown", got.State)
	}
	if got, _ := p.EvalLine(path, 205); got.State != TriTrue {
		t.Errorf("after #endif: got %v, want true", got.State)
	}
}

// configure の雛形（*.h.in）を設定として渡すと、#undef X は「定義されない」ではなく
// 分からないままにする（configure が決める）。値の書かれた #define だけを使う。
func TestConfigTemplateProfile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pg_config.h.in")
	if err := os.WriteFile(path, []byte("/* Define to 1 for assertions. */\n#undef USE_ASSERT_CHECKING\n#cmakedefine HAVE_X\n#define PG_MAJOR 17\n#define VERSION @VERSION@\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := NewProfile()
	if err := p.LoadConfigFile(path, "pg_config.h.in"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"USE_ASSERT_CHECKING": 0, "HAVE_X": 0, "VERSION": 0, "PG_MAJOR": 1} {
		if st, _, _ := p.Lookup(name); st != want {
			t.Errorf("%s: state %d, want %d", name, st, want)
		}
	}
	if !strings.Contains(strings.Join(p.Sources, " "), "configure template") {
		t.Errorf("sources do not say it is a template: %v", p.Sources)
	}
	if !IsConfigTemplate("src/include/pg_config.h.in") || !IsConfigTemplate("config.h.cmake") || IsConfigTemplate("config.h") {
		t.Error("IsConfigTemplate")
	}
}
