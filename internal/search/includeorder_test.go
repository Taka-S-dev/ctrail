package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, s := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Linux カーネルの形のツリーでは、include を include/uapi より先に探すので、<linux/fs.h> は
// 推測ではなく include/linux/fs.h に決まる。
func TestIncludeOrderLinuxLayout(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"Kconfig":                 "mainmenu \"x\"\n",
		"include/linux/fs.h":      "int fs;\n",
		"include/uapi/linux/fs.h": "int ufs;\n",
		"fs/a.c":                  "#include <linux/fs.h>\n",
	})
	o := IncludeOrderFor(root)
	if strings.Join(o.Dirs, ",") != "include,include/uapi" || !strings.HasPrefix(o.Source, "auto:") {
		t.Fatalf("order = %v from %q", o.Dirs, o.Source)
	}
	ns, err := GetFileIncludes(filepath.Join(root, "fs", "a.c"), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 1 || ns[0].ID != "include/linux/fs.h" || ns[0].Heuristic {
		t.Errorf("includes = %+v, want include/linux/fs.h, not guessed", ns)
	}
}

// .ctrail/config.json の "include" が順を決める（よくある形より先）。
func TestIncludeOrderConfig(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		".ctrail/config.json": `{"include": ["b", "a", "../outside", "//server/share"]}`,
		"a/x.h":               "",
		"b/x.h":               "",
		"src/m.c":             "#include <x.h>\n",
	})
	o := IncludeOrderFor(root)
	if strings.Join(o.Dirs, ",") != "b,a" || o.Source != ".ctrail/config.json" {
		t.Fatalf("order = %v from %q", o.Dirs, o.Source)
	}
	ns, err := GetFileIncludes(filepath.Join(root, "src", "m.c"), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 1 || ns[0].ID != "b/x.h" || ns[0].Heuristic {
		t.Errorf("includes = %+v, want b/x.h, not guessed", ns)
	}
}

// compile_commands.json の -I の順と、どの項目にも同じ値で出てくる -D / -U を読む。
// ツリーの外や UNC の -I は使わない。
func TestReadCompileCommands(t *testing.T) {
	root := t.TempDir()
	dir := filepath.ToSlash(root)
	writeTree(t, root, map[string]string{
		"build/compile_commands.json": `[
 {"directory": "` + dir + `", "file": "a.c", "command": "cc -Iinc -I \"sub dir\" -I//server/share -I../out -DUSE_X -DLEVEL=2 -DONLY_A -UNO_Y -c a.c"},
 {"directory": "` + dir + `", "file": "b.c", "arguments": ["cc", "-Isrc/include", "-Iinc", "-DUSE_X", "-DLEVEL=2", "-UNO_Y", "-c", "b.c"]}
]`,
	})
	o := IncludeOrderFor(root)
	if o.Err != "" {
		t.Fatal(o.Err)
	}
	if got := strings.Join(o.Dirs, ","); got != "inc,sub dir,src/include" {
		t.Errorf("dirs = %q", got)
	}
	if got := strings.Join(o.Defines, ","); got != "LEVEL=2,USE_X" {
		t.Errorf("defines = %q", got)
	}
	if got := strings.Join(o.Undefs, ","); got != "NO_Y" {
		t.Errorf("undefs = %q", got)
	}
	if o.Source != "build/compile_commands.json" || o.Entries != 2 {
		t.Errorf("source %q entries %d", o.Source, o.Entries)
	}
}

// ツリーの中のリンクがツリーの外を指すとき、その先の compile_commands.json も Kconfig の
// source の先も、調べも読みもしない（TreeRelPath / TreeFile）。
func TestTreePathLinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{
		"compile_commands.json": `[{"directory": "/", "file": "a.c", "command": "cc -DLEAK -c a.c"}]`,
		"Kconfig":               "config LEAK\n",
	})
	writeTree(t, root, map[string]string{"real/Kconfig": "config IN\n"})
	if !dirLink(outside, filepath.Join(root, "build")) || !dirLink(filepath.Join(root, "real"), filepath.Join(root, "inlink")) {
		t.Skip("cannot create directory links here")
	}
	if p, ok := TreeFile(root, "build/compile_commands.json"); ok {
		t.Errorf("a file behind a link to outside was accepted: %s", p)
	}
	if _, ok := TreeRelPath(root, root, "build/Kconfig"); ok {
		t.Error("a Kconfig behind a link to outside was accepted")
	}
	if _, ok := TreeRelPath(root, root, "inlink/Kconfig"); !ok {
		t.Error("a link inside the tree should be usable")
	}
	o := IncludeOrderFor(root)
	if len(o.Defines) > 0 || o.File != "" {
		t.Errorf("read the outside compile_commands.json: %+v", o)
	}
}
