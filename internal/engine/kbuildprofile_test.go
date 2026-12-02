package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// --define CONFIG_X=m は .config の CONFIG_X=m と同じに読む（CONFIG_X は定義されず、
// CONFIG_X_MODULE が 1）。ifeq ($(CONFIG_X),y) の中の行は、m では作られない。
// 上のディレクトリのビルドのファイルが無いときは、active を読んだ所までの答えとして返す
func TestIfdefKbuildModuleDefine(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"Makefile":              "core-y += drivers/\n",
		"drivers/base/Makefile": "ifeq ($(CONFIG_SYSFS),y)\nobj-$(CONFIG_MODULES) += module.o\nendif\nobj-y += core.o\n",
		"drivers/base/module.c": "int x;\n",
		"drivers/base/core.c":   "int y;\n",
	}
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
	bg := context.Background()
	ctx, err := e.WithProfile(bg, ProfileSpec{Defines: []string{"CONFIG_SYSFS=m", "CONFIG_MODULES"}, NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Ifdef(ctx, "drivers/base/module.c", 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Profile == nil || r.Profile.State != "inactive" {
		t.Errorf("CONFIG_SYSFS=m: %+v", r.Profile)
	}
	ctx, err = e.WithProfile(bg, ProfileSpec{Defines: []string{"CONFIG_SYSFS=y", "CONFIG_MODULES"}, NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	r, err = e.Ifdef(ctx, "drivers/base/module.c", 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Profile == nil || r.Profile.State != "active" || len(r.Profile.Unchecked) != 1 || r.Profile.Unchecked[0] != "drivers/" {
		t.Errorf("CONFIG_SYSFS=y: %+v", r.Profile)
	}
}

// 同じ一覧の行が同じファイルの条件（同じ Makefile の行）を持つとき、2 行目からは繰り返さない
func TestCondNotesMarkRepeatedBuildGate(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"Makefile":             "core-y += drivers/\n",
		"drivers/net/Makefile": "obj-$(CONFIG_NETDEV) += a.o b.o\n",
		"drivers/net/a.c":      "int a;\n",
		"drivers/net/b.c":      "int b;\n",
	}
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
	ctx, err := e.WithProfile(context.Background(), ProfileSpec{Defines: []string{"CONFIG_OTHER"}, NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	cs := e.condNotes(ctx, []Loc{{File: "drivers/net/a.c", Line: 1}, {File: "drivers/net/b.c", Line: 1}})
	if cs[0] == nil || cs[1] == nil || len(cs[0].Build) == 0 || cs[0].BuildRepeat || !cs[1].BuildRepeat || !cs[1].AnswerRepeat {
		t.Fatalf("conds: %+v / %+v", cs[0], cs[1])
	}
}
