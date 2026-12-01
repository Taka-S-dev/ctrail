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

// --config の相対の道は、今のディレクトリにあればそれを、無ければ root からの道として読む。
func TestConfigPathCwdThenRoot(t *testing.T) {
	root := t.TempDir()
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "root.config"), []byte("CONFIG_A=y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "here.config"), []byte("CONFIG_B=y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ arg, want string }{
		{"here.config", "CONFIG_B=1"},
		{"root.config", "CONFIG_A=1"},
	} {
		ctx, err := e.WithProfile(context.Background(), ProfileSpec{Configs: []string{c.arg}, NoDefault: true})
		if err != nil {
			t.Fatalf("%s: %v", c.arg, err)
		}
		p := e.ActiveProfile(ctx)
		name := strings.Split(c.want, "=")[0]
		if got := p.Describe(name); got != c.want {
			t.Errorf("%s: %s = %q, want %q", c.arg, name, got, c.want)
		}
		if c.arg == "here.config" && !strings.Contains(strings.Join(p.Sources, " "), "from the current directory") {
			t.Errorf("sources do not say the file came from the current directory: %v", p.Sources)
		}
	}
	if _, err := e.WithProfile(context.Background(), ProfileSpec{Configs: []string{"none.config"}, NoDefault: true}); err == nil || !strings.Contains(err.Error(), "current directory or under the root") {
		t.Errorf("missing file: %v", err)
	}
}

// compile_commands.json の -D（どの項目にも同じ値のもの）は既定の設定になる。
func TestDefaultProfileFromCompileCommands(t *testing.T) {
	root := t.TempDir()
	dir := filepath.ToSlash(root)
	cc := `[{"directory": "` + dir + `", "file": "a.c", "command": "cc -DUSE_X -c a.c"}]`
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), []byte(cc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.c"), []byte("#ifdef USE_X\nint x;\n#endif\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Ifdef(context.Background(), "a.c", 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.Profile == nil || r.Profile.State != "active" || !strings.Contains(strings.Join(r.Profile.Sources, " "), "compile_commands.json") {
		t.Errorf("profile = %+v", r.Profile)
	}
}
