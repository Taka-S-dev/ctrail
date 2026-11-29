package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTagsTree(t *testing.T, root string, files map[string]string, tags string) {
	t.Helper()
	for p, c := range files {
		writeMkdir(t, filepath.Join(root, p), c)
	}
	write(t, filepath.Join(root, "tags"), tags)
}

// typedef の無い union のタグも、typedef 名がタグ名と違う union も "union X" になること。
func TestStructAliasesUnionKind(t *testing.T) {
	requireRg(t)
	root := t.TempDir()
	writeTagsTree(t, root, map[string]string{
		"u.h": "union bare { int a; long b; };\ntypedef union vv { int x; } vv_t;\nstruct st { int y; };\n",
	}, "bare\tu.h\t/^union bare { int a; long b; };$/;\"\tu\tline:1\n"+
		"vv\tu.h\t/^typedef union vv { int x; } vv_t;$/;\"\tu\tline:2\n"+
		"vv_t\tu.h\t/^typedef union vv { int x; } vv_t;$/;\"\tt\tline:2\ttyperef:union:vv\n"+
		"st\tu.h\t/^struct st { int y; };$/;\"\ts\tline:3\n")
	for owner, want := range map[string]string{"bare": "union bare", "vv": "union vv", "st": "struct st"} {
		got := StructAliases(root, owner)
		if !hasString(got, want) {
			t.Errorf("StructAliases(%q) = %v, want %q", owner, got, want)
		}
		other := "struct " + owner
		if strings.HasPrefix(want, "struct ") {
			other = "union " + owner
		}
		if hasString(got, other) {
			t.Errorf("StructAliases(%q) = %v, must not contain %q", owner, got, other)
		}
	}
}

func hasString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// 同じタグ名の struct が2つのプログラムにあるとき、問い合わせ元に近い方の順を返し、
// 近さが分からなければ食い違いを知らせること。tags を作り直したら古い結果を捨てること。
func TestStructMembersInOrderSameTag(t *testing.T) {
	requireRg(t)
	root := t.TempDir()
	tags := "cfg\tprog_a/cfg.h\t/^struct cfg {$/;\"\ts\tline:1\n" +
		"cfg\tprog_b/cfg.h\t/^struct cfg {$/;\"\ts\tline:1\n"
	writeTagsTree(t, root, map[string]string{
		"prog_a/cfg.h": "struct cfg {\n\tint (*open)(void);\n\tint (*close)(void);\n};\n",
		"prog_b/cfg.h": "struct cfg {\n\tint (*close)(void);\n\tint (*open)(void);\n};\n",
	}, tags)
	names := func(ms []Member) string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Name)
		}
		return strings.Join(out, ",")
	}
	ms, amb := StructMembersInOrder(root, "cfg", filepath.Join(root, "prog_b", "main.c"))
	if amb || names(ms) != "close,open" {
		t.Errorf("near prog_b: %s amb=%v, want close,open", names(ms), amb)
	}
	ms, amb = StructMembersInOrder(root, "cfg", filepath.Join(root, "prog_a", "x", "main.c"))
	if amb || names(ms) != "open,close" {
		t.Errorf("near prog_a: %s amb=%v, want open,close", names(ms), amb)
	}
	if _, amb = StructMembersInOrder(root, "cfg", ""); !amb {
		t.Error("without a file the two definitions must be reported as ambiguous")
	}

	// tags を作り直す（prog_b だけにする）と、控えの結果ではなく新しい索引で答える
	write(t, filepath.Join(root, "tags"), "cfg\tprog_b/cfg.h\t/^struct cfg {$/;\"\ts\tline:1\n")
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(root, "tags"), later, later); err != nil {
		t.Fatal(err)
	}
	ms, amb = StructMembersInOrder(root, "cfg", "")
	if amb || names(ms) != "close,open" {
		t.Errorf("after re-index: %s amb=%v, want close,open", names(ms), amb)
	}
}

// openssl 風の最小モデル: typedef SSL → struct ssl_st、メンバーにポインタと値の両方。
func typeFixture() (SymbolsByKind, []string) {
	syms := SymbolsByKind{
		Types: []string{"RECORD_LAYER", "SSL", "SSL3_RECORD", "record_layer_st", "ssl3_record_st", "ssl_st"},
		Members: map[string][]Member{
			"ssl_st":          {{"rlayer", "RECORD_LAYER"}, {"version", "int"}, {"session", "SSL_SESSION *"}},
			"record_layer_st": {{"rrec", "SSL3_RECORD *"}, {"numrpipes", "size_t"}},
			"ssl3_record_st":  {{"length", "size_t"}, {"type", "int"}},
		},
		Typedefs: map[string]string{
			"SSL":          "struct ssl_st",
			"RECORD_LAYER": "struct record_layer_st",
			"SSL3_RECORD":  "struct ssl3_record_st",
		},
		Globals: map[string]string{"g_default_ctx": "SSL *", "openssl_configured": "int"},
		Macros:  []string{"OPENSSL_free", "SSL3_RT_HEADER_LENGTH", "SSL_OP_ALL"},
	}
	src := `int ssl3_get_record(SSL *s, size_t max)
{
    int enc_err, rret;
    SSL3_RECORD *rr, *thisrr;
    RECORD_LAYER rl;
    rr = s->rlayer.rrec;
    return 0;
}
`
	return syms, strings.Split(src, "\n")
}

func TestParseStructBodyHandlesWhatCtagsMisses(t *testing.T) {
	lines := strings.Split(`/* comment */
typedef struct ex_callbacks_st {
    STACK_OF(EX_CALLBACK) *meth;      /* macro-typed: ctags drops this */
    void (*free_func)(void *parent);   /* function pointer */
    unsigned char buf[16];
    unsigned int flags : 3;
    union {
        int as_int;
        long as_long;
    } u;
    int a, b;
} EX_CALLBACKS;
`, "\n")
	got := parseStructBody(lines, 2)
	names := []string{}
	for _, m := range got {
		names = append(names, m.Name)
	}
	want := "meth,free_func,buf,flags,as_int,as_long,u,a,b"
	if strings.Join(names, ",") != want {
		t.Errorf("members = %v, want %s", names, want)
	}
	if got[0].Type != "STACK_OF(EX_CALLBACK) *" {
		t.Errorf("meth type = %q", got[0].Type)
	}
}

// ctags の入れ子表記 `outer::inner` は末尾（直接の持ち主）でメンバ表を引く。
// 無名 struct の内部名もそのまま鍵になる。
func TestResolveStructFollowsNestedScope(t *testing.T) {
	syms := SymbolsByKind{Members: map[string][]Member{
		"ssl_st":  {{Name: "ext", Type: "struct ssl_st::__anon1"}},
		"__anon1": {{Name: "early_data", Type: "int"}},
	}}
	if got, ok := resolveStruct(syms, "struct ssl_st::__anon1"); !ok || got != "__anon1" {
		t.Errorf("resolveStruct(nested anon) = %q %v, want __anon1", got, ok)
	}
	if got, ok := resolveStruct(syms, "struct ssl_st"); !ok || got != "ssl_st" {
		t.Errorf("resolveStruct(plain) = %q %v", got, ok)
	}
	// 配列の変数の型（ctags は添字ごと記録する）
	if got, ok := resolveStruct(syms, "struct ssl_st[1]"); !ok || got != "ssl_st" {
		t.Errorf("resolveStruct(array) = %q %v, want ssl_st", got, ok)
	}
}

// * の後ろの修飾子付きの引数も型が読めること（`struct foo *const c` など）。
func TestParamDeclPointerQualifiers(t *testing.T) {
	syms, _ := typeFixture()
	for _, p := range []string{
		"const struct ssl_st *const c",
		"struct ssl_st * const c",
		"struct ssl_st *restrict c",
		"struct ssl_st *__restrict c",
		"SSL *const volatile c",
		"SSL **const c",
	} {
		d, ok := paramDecl(syms, p)
		if !ok || d.name != "c" || !d.ptr || strings.Contains(d.typ, "restrict") || strings.HasSuffix(d.typ, "const") || strings.HasSuffix(d.typ, "volatile") {
			t.Errorf("paramDecl(%q) = %+v, %v", p, d, ok)
		}
	}
}
