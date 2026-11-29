package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSignatureAt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.c")
	src := "/*\n * Reads up to len bytes.\n * Returns the count.\n */\nstatic int\nread_some(char *buf,\n          int len)\n{\n\treturn 0;\n}\n\n// Two lines\n// of comment.\n#define MAX_LEN(x) \\\n\t((x) * 2)\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	sig, doc := signatureAt(p, 6, "func")
	if sig != "static int read_some(char *buf, int len)" || doc != "Reads up to len bytes. Returns the count." {
		t.Errorf("func: sig %q doc %q", sig, doc)
	}
	sig, doc = signatureAt(p, 14, "define")
	if sig != "#define MAX_LEN(x) ((x) * 2)" || doc != "Two lines of comment." {
		t.Errorf("define: sig %q doc %q", sig, doc)
	}
}
