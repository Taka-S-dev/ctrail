package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMacroSidecarRoundTrip(t *testing.T) {
	dir := t.TempDir()
	mtime := time.Unix(1700000000, 123456789)
	size := int64(1024)
	syms := SymbolsByKind{Macros: []string{"MAX_SIZE", "MY_FLAG", "SSL_EARLY_DATA_NONE"}}

	saveMacroSidecar(dir, mtime, size, syms)

	got, ok := loadMacroSidecar(dir, mtime, size)
	if !ok {
		t.Fatal("expected sidecar to load with matching mtime/size")
	}
	if len(got.Macros) != 3 || got.Macros[0] != "MAX_SIZE" || got.Macros[2] != "SSL_EARLY_DATA_NONE" {
		t.Errorf("macros = %v, want original 3 entries", got.Macros)
	}

	// mtime / size が違えば古いキャッシュとして拒否される
	if _, ok := loadMacroSidecar(dir, mtime.Add(time.Second), size); ok {
		t.Error("stale mtime should be rejected")
	}
	if _, ok := loadMacroSidecar(dir, mtime, size+1); ok {
		t.Error("stale size should be rejected")
	}
}

func TestMacroSidecarCorrupted(t *testing.T) {
	dir := t.TempDir()
	if err := EnsureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(macroSidecarPath(dir), []byte("not a sidecar\njunk\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadMacroSidecar(dir, time.Now(), 1); ok {
		t.Error("corrupted sidecar must be rejected, not loaded")
	}
}

// ヘッダが正しくても終端行の無いファイル（書き込み途中で切れたもの）は読まない。
// 読むと後ろのセクションが欠けた表を完全なものとして使ってしまう。
func TestMacroSidecarTruncated(t *testing.T) {
	dir := t.TempDir()
	mtime := time.Unix(1700000000, 0)
	size := int64(10)
	syms := SymbolsByKind{Macros: []string{"A", "B"}, Types: []string{"t"}}
	saveMacroSidecar(dir, mtime, size, syms)
	data, err := os.ReadFile(macroSidecarPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loadMacroSidecar(dir, mtime, size); !ok {
		t.Fatal("complete sidecar should load")
	}
	// 途中で切る: members から後ろのセクションと終端行を落とす
	cut := strings.Index(string(data), macroSidecarMembersMarker)
	if cut < 0 {
		t.Fatal("members marker not found")
	}
	if err := os.WriteFile(macroSidecarPath(dir), data[:cut], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadMacroSidecar(dir, mtime, size); ok {
		t.Error("truncated sidecar must be rejected")
	}
	// 一時ファイルが作業フォルダに残らない
	ents, _ := os.ReadDir(StateDir(dir))
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

func TestMacroSidecarMissing(t *testing.T) {
	if _, ok := loadMacroSidecar(t.TempDir(), time.Now(), 1); ok {
		t.Error("missing sidecar must report ok=false")
	}
}

func TestLruFileCacheClear(t *testing.T) {
	c := &lruFileCache{budget: 1000, items: map[string]*cacheEntry{}}
	c.put("a", fileStamp{ok: true}, []string{"x"}, 10)
	c.put("b", fileStamp{ok: true}, []string{"y"}, 20)
	c.clear()
	if c.total != 0 || len(c.items) != 0 || c.order.Len() != 0 {
		t.Errorf("clear left state behind: total=%d items=%d order=%d", c.total, len(c.items), c.order.Len())
	}
	// クリア後も普通に使える
	mt := fileStamp{ok: true, mtime: time.Now().UnixNano()}
	c.put("c", mt, []string{"z"}, 5)
	if _, ok := c.get("c", mt); !ok {
		t.Error("cache should be usable after clear")
	}
}

func TestMacroSidecarPathStaysInRoot(t *testing.T) {
	p := macroSidecarPath(`C:\repo`)
	if filepath.Dir(p) != filepath.Join(`C:\repo`, StateDirName) {
		t.Errorf("sidecar must live in the root's state dir, got %s", p)
	}
}

func TestCtagsPatternText(t *testing.T) {
	tests := []struct {
		name string
		addr string
		want string
	}{
		{"function", `/^static struct blkcg_gq *blkg_alloc(struct blkcg *blkcg,$/;"`, `static struct blkcg_gq *blkg_alloc(struct blkcg *blkcg,`},
		{"indentation and column padding collapse to single spaces", "/^\tblkcg_pol_alloc_pd_fn\t\t*pd_alloc_fn;$/;\"", `blkcg_pol_alloc_pd_fn *pd_alloc_fn;`},
		{"no extension fields", `/^#define FOO 1$/`, `#define FOO 1`},
		{"escaped slash", `/^\/* comment *\/$/;"`, `/* comment */`},
		{"semicolon-quote inside pattern", `/^	foo(";");$/;"`, `foo(";");`},
		{"line number address has no pattern", `182;"`, ``},
		{"unanchored pattern", `/foo/;"`, `foo`},
		{"garbage", `x`, ``},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ctagsPatternText(tt.addr); got != tt.want {
				t.Errorf("ctagsPatternText(%q) = %q, want %q", tt.addr, got, tt.want)
			}
		})
	}
}

// 実際の tags では検索パターンが定義行のインデントタブをそのまま含む。
// タブ分割でフィールドを取ると壊れる（構造体メンバはほぼ必ずこの形）。
func TestCtagsParseLine(t *testing.T) {
	// 絶対パスは実行中の OS の形式で組み立てる。"C:/..." をベタ書きすると
	// Windows でしか通らない（他 OS では相対パス扱いになり dir と連結される）。
	dir := t.TempDir()
	t.Run("pattern containing tabs", func(t *testing.T) {
		// tags は絶対パスもスラッシュ区切りで書くため、区切りを揃えて渡す
		line := "pd_alloc_fn\t" + filepath.ToSlash(filepath.Join(dir, "blk-cgroup.h")) + "\t" +
			"/^\tblkcg_pol_alloc_pd_fn\t\t*pd_alloc_fn;$/;\"\tm\tline:182\tstruct:blkcg_policy"
		h := ctagsParseLine(line, "pd_alloc_fn", dir)
		if h == nil {
			t.Fatal("returned nil")
		}
		if h.Text != "blkcg_pol_alloc_pd_fn *pd_alloc_fn;" {
			t.Errorf("Text = %q, want the definition line", h.Text)
		}
		if h.Name != "pd_alloc_fn" {
			t.Errorf("Name = %q", h.Name)
		}
		if h.Kind != "member" {
			t.Errorf("Kind = %q, want member", h.Kind)
		}
		if h.Line != 182 {
			t.Errorf("Line = %d, want 182", h.Line)
		}
		// tags は絶対パスをスラッシュ区切りで持つ。gtags 経由のヒットと
		// 同じファイルが別物にならないよう OS の区切りに揃える。
		if h.File != filepath.Join(dir, "blk-cgroup.h") {
			t.Errorf("File = %q, want the OS-normalized form", h.File)
		}
	})

	t.Run("relative path is resolved against dir", func(t *testing.T) {
		h := ctagsParseLine("recipe_load\tsrc/recipe.c\t/^int recipe_load(void)$/;\"\tf\tline:10", "recipe_load", dir)
		if h == nil {
			t.Fatal("returned nil")
		}
		if h.File != filepath.Join(dir, "src", "recipe.c") {
			t.Errorf("File = %q", h.File)
		}
		if h.Text != "int recipe_load(void)" {
			t.Errorf("Text = %q", h.Text)
		}
	})

	t.Run("line number address falls back to the symbol name", func(t *testing.T) {
		h := ctagsParseLine("FOO\tsrc/a.h\t42;\"\td", "FOO", dir)
		if h == nil {
			t.Fatal("returned nil")
		}
		if h.Line != 42 {
			t.Errorf("Line = %d, want 42", h.Line)
		}
		if h.Text != "FOO" {
			t.Errorf("Text = %q, want the symbol name fallback", h.Text)
		}
	})

	t.Run("unresolvable line is dropped", func(t *testing.T) {
		if h := ctagsParseLine("FOO\tsrc/a.h\t/^#define FOO$/", "FOO", dir); h != nil {
			t.Errorf("want nil for a hit with no line number, got %+v", h)
		}
	})

	t.Run("malformed lines are dropped", func(t *testing.T) {
		for _, line := range []string{"", "FOO", "FOO\tsrc/a.h"} {
			if h := ctagsParseLine(line, "FOO", dir); h != nil {
				t.Errorf("ctagsParseLine(%q) = %+v, want nil", line, h)
			}
		}
	})
}

// ソート済み tags でも、先頭に "!" より前に並ぶ名前のタグ（minified JS から
// 拾われる空白始まりの名前など）があるとヘッダが1行目に来ない。
// そこで打ち切ると未ソート扱いになり、全検索が rg の全走査に落ちて
// 200 倍遅くなる（openssl の tags で実際に踏んだ）。
func TestCtagsReadSortedFlagAfterJunkTags(t *testing.T) {
	dir := t.TempDir()
	tags := filepath.Join(dir, "tags")
	content := " \t./html/jquery.js\t/^!function(e,t){}/;\"\tp\tline:2\n" +
		" \t./ssl/html/jquery.js\t/^!function(e,t){}/;\"\tp\tline:2\n" +
		"!_TAG_EXTRA_DESCRIPTION\tanonymous\n" +
		"!_TAG_FILE_FORMAT\t2\t/extended format/\n" +
		"!_TAG_FILE_SORTED\t1\t/0=unsorted, 1=sorted, 2=foldcase/\n" +
		"BN_add_word\t./crypto/bn/bn_word.c\t/^int BN_add_word(void)$/;\"\tf\tline:98\n"
	if err := os.WriteFile(tags, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ctagsReadSortedFlag(tags); got != 1 {
		t.Errorf("sorted = %d, want 1（ヘッダの前にタグ行があっても見つけること）", got)
	}
}

func TestCtagsReadSortedFlagUnsorted(t *testing.T) {
	dir := t.TempDir()
	tags := filepath.Join(dir, "tags")
	content := "!_TAG_FILE_SORTED\t0\t/0=unsorted/\n" +
		"zz_last\t./a.c\t/^void zz_last(void)$/;\"\tf\n"
	if err := os.WriteFile(tags, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ctagsReadSortedFlag(tags); got != 0 {
		t.Errorf("sorted = %d, want 0", got)
	}
}

// tags のファイル欄が絶対パスでも、次の行を読む必要のある読み違い（関数名が次の行に
// あるもの）を解決できること。tags のフォルダとつなぐと存在しないパスになっていた。
func TestCtagsParseSymbolsAbsolutePaths(t *testing.T) {
	root := t.TempDir()
	cfile := filepath.Join(root, "cms.c")
	write(t, cfile, "static STACK_OF(CMS_CertificateChoices)\n**cms_get0_certificate_choices(CMS_ContentInfo *cms)\n{\n}\n")
	tags := "STACK_OF\t" + filepath.ToSlash(cfile) + "\t/^static STACK_OF(CMS_CertificateChoices)$/;\"\tf\tline:1\n" +
		"STACK_OF\t" + filepath.ToSlash(filepath.Join(root, "safestack.h")) + "\t/^# define STACK_OF(type) struct stack_st_##type$/;\"\td\tline:1\n"
	tagsPath := filepath.Join(root, "tags")
	write(t, tagsPath, tags)
	syms, err := ctagsParseSymbols(tagsPath)
	if err != nil {
		t.Fatal(err)
	}
	hs := syms.Misreads["cms_get0_certificate_choices"]
	if len(hs) != 1 || hs[0].File != "cms.c" {
		t.Fatalf("misreads = %+v, want one for cms_get0_certificate_choices in cms.c", syms.Misreads)
	}
}

// tags はクローンしたリポジトリに入っていることがあり信用できない。UNC・ツリーの外の
// 絶対パス・../ で抜ける欄は開かず、返さない。普通の相対パスとツリーの中の絶対パスは通す。
func TestTagsUntrustedPaths(t *testing.T) {
	requireRg(t)
	root := t.TempDir()
	outside := t.TempDir()
	write(t, filepath.Join(root, "a.c"), "STACK_OF(X)\n*rel_fn(void)\n{\n}\n")
	write(t, filepath.Join(root, "b.c"), "STACK_OF(X)\n*abs_fn(void)\n{\n}\n")
	write(t, filepath.Join(outside, "o.c"), "STACK_OF(X)\n*out_fn(void)\n{\n}\n")
	line := func(name, file string) string {
		return name + "\t" + file + "\t/^STACK_OF(X)$/;\"\tf\tline:1\n"
	}
	def := "STACK_OF\tsafestack.h\t/^# define STACK_OF(type) struct stack_st_##type$/;\"\td\tline:1\n"
	bad := []string{
		`\\attacker\share\x.c`,
		"//attacker/share/y.c",
		`\\?\C:\z.c`,
		`\\.\pipe\p.c`,
		filepath.ToSlash(filepath.Join(outside, "o.c")),
		"../" + filepath.Base(outside) + "/o.c",
		"sub/../../e.c",
	}
	tags := def + line("STACK_OF", "a.c") + line("STACK_OF", filepath.ToSlash(filepath.Join(root, "b.c")))
	for _, b := range bad {
		tags += line("STACK_OF", b)
	}
	write(t, filepath.Join(root, "tags"), tags)

	for _, b := range bad {
		if p, ok := tagsFilePath(root, b); ok {
			t.Errorf("tagsFilePath(%q) = %q, want rejected", b, p)
		}
	}
	if p, ok := tagsFilePath(root, "./a.c"); !ok || p != filepath.Join(root, "a.c") {
		t.Errorf("relative entry: %q, %v", p, ok)
	}

	syms, err := ctagsParseSymbols(filepath.Join(root, "tags"))
	if err != nil {
		t.Fatal(err)
	}
	if len(syms.Misreads["rel_fn"]) != 1 || len(syms.Misreads["abs_fn"]) != 1 {
		t.Errorf("good entries lost: %+v", syms.Misreads)
	}
	if len(syms.Misreads) != 2 {
		t.Errorf("misreads from untrusted entries: %+v", syms.Misreads)
	}

	hits, err := CtagsFindDefinitions("STACK_OF", root)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, h := range hits {
		got[h.File] = true
		if !pathWithin(root, h.File) {
			t.Errorf("hit outside the root: %q", h.File)
		}
	}
	if !got[filepath.Join(root, "a.c")] || !got[filepath.Join(root, "b.c")] {
		t.Errorf("hits = %+v, want a.c and b.c", hits)
	}
}

func TestPathWithin(t *testing.T) {
	base := filepath.Join(t.TempDir(), "ab")
	if !pathWithin(base, filepath.Join(base, "x.c")) || !pathWithin(base, base) {
		t.Error("inside paths must be within")
	}
	if pathWithin(base, base+"c"+string(filepath.Separator)+"x.c") {
		t.Error("sibling with the same prefix must not be within")
	}
}

// 定義と宣言の選り分けはファイルを開く。リンクでツリーの外に出る欄は、選り分けの前に
// 落とすので、外のファイルは一度も読まれない（tags が並べ替え済みでも、そうでなくても）。
func TestCtagsFindDefinitionsNeverOpensOutside(t *testing.T) {
	requireRg(t)
	for _, sorted := range []bool{false, true} {
		root := t.TempDir()
		outside := t.TempDir()
		writeMkdir(t, filepath.Join(outside, "dir", "o.c"), "int target(void);\n")
		writeMkdir(t, filepath.Join(root, "in.c"), "int target(void)\n{\n}\n")
		if !dirLink(filepath.Join(outside, "dir"), filepath.Join(root, "dir_link")) {
			t.Skip("cannot create directory links here")
		}
		head := ""
		if sorted {
			head = "!_TAG_FILE_SORTED\t1\t/0=unsorted, 1=sorted, 2=foldcase/\n"
		}
		write(t, filepath.Join(root, "tags"), head+
			"target\tdir_link/o.c\t/^int target(void);$/;\"\tf\tline:1\n"+
			"target\tin.c\t/^int target(void)$/;\"\tf\tline:1\n")

		var read []string
		cachedLinesHook = func(p string) { read = append(read, p) }
		hits, err := CtagsFindDefinitions("target", root)
		cachedLinesHook = nil
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range read {
			if !pathWithin(root, p) || strings.Contains(filepath.ToSlash(p), "dir_link") {
				t.Errorf("sorted=%v: read %s, which is outside the tree through a link", sorted, p)
			}
		}
		if len(hits) != 1 || hits[0].File != filepath.Join(root, "in.c") {
			t.Errorf("sorted=%v: hits = %+v, want only in.c", sorted, hits)
		}
	}
}

// 定数の一覧（value・enum が使う）も、tags の欄が UNC・ツリーの外・リンクで外に出るものを捨てる
func TestCtagsConstantsDropsUntrustedPaths(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeMkdir(t, filepath.Join(root, "in.h"), "#define K_IN 1\n")
	writeMkdir(t, filepath.Join(outside, "dir", "o.h"), "#define K_LINK 2\n")
	linked := dirLink(filepath.Join(outside, "dir"), filepath.Join(root, "dir_link"))
	write(t, filepath.Join(root, "tags"),
		"K_ABS\t"+filepath.ToSlash(filepath.Join(outside, "o.h"))+"\t/^#define K_ABS 3$/;\"\td\tline:1\n"+
			"K_IN\tin.h\t/^#define K_IN 1$/;\"\td\tline:1\n"+
			"K_LINK\tdir_link/o.h\t/^#define K_LINK 2$/;\"\td\tline:1\n"+
			"K_UNC\t//host/share/x.h\t/^#define K_UNC 4$/;\"\td\tline:1\n"+
			"K_UP\t../x.h\t/^#define K_UP 5$/;\"\td\tline:1\n")
	got, err := CtagsConstants(root, "")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, c := range got {
		names[c.Name] = true
		if !pathWithin(root, c.File) {
			t.Errorf("constant from outside the tree: %+v", c)
		}
	}
	if !names["K_IN"] {
		t.Errorf("the in-tree constant was lost: %+v", got)
	}
	for _, bad := range []string{"K_ABS", "K_UNC", "K_UP"} {
		if names[bad] {
			t.Errorf("%s from an untrusted path was kept", bad)
		}
	}
	if linked && names["K_LINK"] {
		t.Error("a constant reached through a link out of the tree was kept")
	}
}
