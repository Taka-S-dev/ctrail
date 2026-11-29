package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// .ctrail/config.json の "profile" が既定の設定になる。問い合わせの --define は
// それに足され、--no-profile なら既定を使わない。
func TestDefaultProfileFromConfig(t *testing.T) {
	root := t.TempDir()
	write := func(rel, s string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("cfg.h", "#define HAVE_A 1\n/* #undef HAVE_B */\n")
	write(".ctrail/config.json", `{"exclude": [], "profile": {"config": ["cfg.h"], "undef": ["NO_C"]}}`)
	write("a.c", "#if HAVE_A && defined(USE_X)\nint x;\n#endif\n#ifdef HAVE_B\nint y;\n#endif\n")
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	state := func(ctx context.Context, line int) string {
		t.Helper()
		r, err := e.Ifdef(ctx, "a.c", line)
		if err != nil {
			t.Fatal(err)
		}
		if r.Profile == nil {
			return "none"
		}
		return r.Profile.State + " " + strings.Join(r.Profile.By, ",")
	}
	bg := context.Background()
	if got := state(bg, 2); got != "unknown USE_X not given" {
		t.Errorf("default profile, line 2: %q", got)
	}
	if got := state(bg, 5); got != "inactive HAVE_B undefined" {
		t.Errorf("default profile, line 5: %q", got)
	}
	ctx, err := e.WithProfile(bg, ProfileSpec{Defines: []string{"USE_X"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := state(ctx, 2); got != "active HAVE_A=1,USE_X=1" {
		t.Errorf("default plus --define, line 2: %q", got)
	}
	ctx, err = e.WithProfile(bg, ProfileSpec{NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := state(ctx, 2); got != "none" {
		t.Errorf("--no-profile, line 2: %q", got)
	}
	if _, err := e.WithProfile(bg, ProfileSpec{Configs: []string{"missing.config"}}); err == nil {
		t.Error("a missing --config should be an error")
	}
	if _, err := e.WithProfile(bg, ProfileSpec{Defines: []string{"1BAD"}}); err == nil {
		t.Error("a bad --define name should be an error")
	}
}
