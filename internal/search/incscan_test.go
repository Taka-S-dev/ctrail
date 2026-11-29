package search

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// コメントの中の #include は拾わず、引用符の中の名前と継続行は残す。
func TestScanIncludeDirectives(t *testing.T) {
	src := strings.Join([]string{
		`#include "a.h"`,               // 1
		`/*`,                           // 2
		`#include "in_block.h"`,        // 3
		`*/`,                           // 4
		`// #include "line_comment.h"`, // 5
		`/* x */ #include <b.h>`,       // 6
		`#  include  "c//d.h" // tail`, // 7
		`#include \`,                   // 8
		`  "e.h"`,                      // 9
		`int s = "#include \"f.h\"";`,  // 10
		`/* a */ /* b`,                 // 11
		`#include "in_second_block.h"`, // 12
		`*/ #include "g.h"`,            // 13
		`# /* c */ include <h.h>`,      // 14
		`#include FOO_H`,               // 15
		`#include_next <i.h>`,          // 16
	}, "\n")
	got := scanIncludeDirectives(strings.Split(src, "\n"))
	want := []includeDirective{
		{Line: 1, Name: "a.h"},
		{Line: 6, Name: "b.h", System: true},
		{Line: 7, Name: "c//d.h"},
		{Line: 8, Name: "e.h"},
		// コメントが空白 1 つになるので、閉じた後ろの # は行頭にある
		{Line: 13, Name: "g.h"},
		{Line: 14, Name: "h.h", System: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

// 複数行のコメントの中の #include は、順向きでも逆向きでも依存にしない。
func TestIncludesSkipBlockComments(t *testing.T) {
	requireRg(t)
	dir := t.TempDir()
	SetExcludes(dir, nil)
	writeMkdir(t, filepath.Join(dir, "base.h"), "/* base */\n")
	writeMkdir(t, filepath.Join(dir, "used.h"), "/* used */\n")
	file := filepath.Join(dir, "a.c")
	writeMkdir(t, file, "/*\n#include \"base.h\"\n*/\n#include \\\n\"used.h\"\nint a;\n")

	nodes, err := GetFileIncludes(file, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].ID != "used.h" {
		t.Errorf("forward includes = %+v, want only used.h", nodes)
	}
	by, err := IncludersIndex(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(by[FileKey("base.h")]) != 0 {
		t.Errorf("commented include counted in reverse index: %v", by)
	}
	if got := by[FileKey("used.h")]; len(got) != 1 || got[0] != "a.c" {
		t.Errorf("continued include missing from reverse index: %v", by)
	}
	inc, err := GetIncludedBy(filepath.Join(dir, "base.h"), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(inc) != 0 {
		t.Errorf("GetIncludedBy reported the commented include: %+v", inc)
	}
}
