package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func levelTree(t *testing.T, files map[string]string) *Engine {
	t.Helper()
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// 貼られた行の頭の重さ（"ERROR:"）と違う重さで出す所（FATAL で終わる道具）は、文字が多く
// 合っても、その重さで出す所より下に並ぶ
func TestLogsiteLevelInTextRanksSites(t *testing.T) {
	e := levelTree(t, map[string]string{
		"backend/md.c": `void mdread(void)
{
	ereport(ERROR,
			(errmsg("could not read blocks %u..%u in file \"%s\": read only %zu of %zu bytes",
					a, b, path, n, m)));
}
`,
		"bin/check.c": `void scan_file(void)
{
	pg_fatal("could not read block %u in file \"%s\": read %d of %d", blk, fn, r, n);
}
`,
	})
	r, err := e.Logsite(context.Background(), LogsiteOptions{Text: `2024-05-01 10:00:00.123 UTC [12345] ERROR:  could not read block 12 in file "base/16384/16385": read only 0 of 8192 bytes`})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) != 2 || r.Hits[0].File != "backend/md.c" || r.TextLevel != "ERROR" {
		t.Fatalf("hits %+v, text level %q; want backend/md.c first", r.Hits, r.TextLevel)
	}
	if r.Hits[1].Level != "fatal" {
		t.Errorf("pg_fatal site level %q, want fatal", r.Hits[1].Level)
	}
	// 重さが出ていなければ、文字の多く合う所が先のまま
	r, err = e.Logsite(context.Background(), LogsiteOptions{Text: `could not read block 12 in file "base/16384/16385": read only 0 of 8192 bytes`})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) != 2 || r.Hits[0].File != "bin/check.c" {
		t.Fatalf("without a level: hits %+v; want bin/check.c first", r.Hits)
	}
}

// --group は同じ文を出す所をディレクトリ（ファイル、関数）ごとに数える
func TestLogsiteGroup(t *testing.T) {
	site := func(fn string) string {
		return "void " + fn + "(void)\n{\n\telog(ERROR, \"cache lookup failed for relation %u\", relid);\n}\n"
	}
	e := levelTree(t, map[string]string{
		"commands/a.c": site("a1") + site("a2"),
		"commands/b.c": site("b1"),
		"catalog/c.c":  site("c1"),
	})
	ctx := context.Background()
	r, err := e.Logsite(ctx, LogsiteOptions{Text: "cache lookup failed for relation 16384", Group: "dir"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) != 0 || len(r.Groups) != 2 || r.Groups[0].Key != "commands/" || r.Groups[0].Count != 3 || r.Groups[0].Best != 3 || r.Groups[1].Key != "catalog/" {
		t.Fatalf("group dir: %+v", r.Groups)
	}
	r, err = e.Logsite(ctx, LogsiteOptions{Text: "cache lookup failed for relation 16384", Group: "func", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Groups) != 2 || r.More != 2 {
		t.Fatalf("group func, limit 2: %+v more %d", r.Groups, r.More)
	}
	if _, err := e.Logsite(ctx, LogsiteOptions{Text: "x y z w", Group: "bogus"}); err == nil {
		t.Error("group bogus: no error")
	}
}
