package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func kbuildTree(t *testing.T, files map[string]string) string {
	t.Helper()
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
	return root
}

func gateConds(g *FileGate) string {
	if g == nil {
		return "nil"
	}
	var cs []string
	for _, f := range g.Frames {
		cs = append(cs, f.Cond)
	}
	return strings.Join(cs, " | ")
}

func TestKbuildGate(t *testing.T) {
	root := kbuildTree(t, map[string]string{
		"Kbuild":      "obj-y += fs/\nobj-$(CONFIG_NET) += net/\n",
		"fs/Makefile": "obj-$(CONFIG_EXT4_FS) += ext4/\n",
		"fs/ext4/Makefile": `obj-$(CONFIG_EXT4_FS) += ext4.o
ext4-y := a.o \
	b.o
ext4-$(CONFIG_FS_VERITY) += verity.o
ifdef CONFIG_DEBUG
ext4-y += dbg.o
else ifeq ($(CONFIG_TRACE),m)
ext4-y += trc.o
else
ext4-y += plain.o
endif
ifeq ($(ARCH),x86)
ext4-y += arch.o
endif
obj-$(subst m,y,$(CONFIG_ODD)) += odd.o
hostprogs := gen
gen-objs := gen.o
x.o: y.h
	$(Q)echo nope.o += a.o
`,
		"fs/ext4/a.c": "", "fs/ext4/b.c": "", "fs/ext4/verity.c": "", "fs/ext4/dbg.c": "", "fs/ext4/trc.c": "",
		"fs/ext4/plain.c": "", "fs/ext4/arch.c": "", "fs/ext4/odd.c": "", "fs/ext4/gen.c": "", "fs/ext4/inc.c": "",
		"fs/ext4/x.h":       "",
		"net/core/Makefile": "obj-y += sock.o\n",
		"net/core/sock.c":   "",
		"tools/Makefile":    "all:\n\tcc -o t t.c\n",
		"tools/t.c":         "",
	})
	k := NewKbuildReader(root)
	cases := map[string]string{
		"fs/ext4/a.c":      "CONFIG_EXT4_FS | CONFIG_EXT4_FS",
		"fs/ext4/b.c":      "CONFIG_EXT4_FS | CONFIG_EXT4_FS",
		"fs/ext4/verity.c": "CONFIG_EXT4_FS | CONFIG_EXT4_FS | CONFIG_FS_VERITY",
		"fs/ext4/dbg.c":    "CONFIG_EXT4_FS | CONFIG_EXT4_FS | CONFIG_DEBUG",
		"fs/ext4/trc.c":    "CONFIG_EXT4_FS | CONFIG_EXT4_FS | !CONFIG_DEBUG && CONFIG_TRACE=m",
		"fs/ext4/plain.c":  "CONFIG_EXT4_FS | CONFIG_EXT4_FS | !CONFIG_DEBUG && CONFIG_TRACE!=m",
		"fs/ext4/arch.c":   "CONFIG_EXT4_FS | CONFIG_EXT4_FS | unknown (make condition ifeq ($(ARCH),x86))",
		"fs/ext4/odd.c":    "CONFIG_EXT4_FS | unknown (obj-$(subst m,y,$(CONFIG_ODD)))",
		"fs/ext4/gen.c":    "CONFIG_EXT4_FS | unknown (gen.o is not listed in fs/ext4/Makefile)",
		"fs/ext4/inc.c":    "CONFIG_EXT4_FS | unknown (inc.o is not listed in fs/ext4/Makefile)",
		"fs/ext4/x.h":      "nil",
		"net/core/sock.c":  "CONFIG_NET",
		"tools/t.c":        "nil",
	}
	for rel, want := range cases {
		got := gateConds(k.Gate(filepath.Join(root, filepath.FromSlash(rel))))
		if got != want {
			t.Errorf("%s: got %q, want %q", rel, got, want)
		}
	}
	// net/ の Makefile が無い（一部だけのツリー）: 上は読まずに止めた、と言う
	if g := k.Gate(filepath.Join(root, "net", "core", "sock.c")); g == nil || !strings.Contains(g.Stop, "net/ has no Makefile") {
		t.Errorf("net/core/sock.c: stop = %+v", g)
	}
}

func TestEvalGate(t *testing.T) {
	root := kbuildTree(t, map[string]string{
		"d/Makefile": "obj-$(CONFIG_A) += a.o\nobj-y += c.o\nobj-$(CONFIG_B) += b.o\nobj-$(CONFIG_C) += b.o\n" +
			"ifeq ($(CONFIG_Y),y)\nobj-y += y.o\nendif\n",
		"d/a.c": "", "d/b.c": "", "d/c.c": "", "d/y.c": "",
	})
	k := NewKbuildReader(root)
	gate := func(f string) *FileGate { return k.Gate(filepath.Join(root, "d", f)) }
	prof := func(defs map[string]string, undefs ...string) *Profile {
		p := NewProfile()
		for n, v := range defs {
			p.Define(n, v)
		}
		for _, n := range undefs {
			p.Undef(n)
		}
		return p
	}
	cases := []struct {
		name string
		file string
		p    *Profile
		want Tri
	}{
		{"y builds", "a.c", prof(map[string]string{"CONFIG_A": "1"}), TriTrue},
		{"m builds", "a.c", prof(map[string]string{"CONFIG_A_MODULE": "1"}, "CONFIG_A"), TriTrue},
		{"undef alone is off", "a.c", prof(nil, "CONFIG_A"), TriFalse},
		{"not given is unknown", "a.c", prof(nil), TriUnknown},
		{"module undef alone is unknown", "a.c", prof(nil, "CONFIG_A_MODULE"), TriUnknown},
		{"obj-y has no frame", "c.c", prof(nil), TriTrue},
		{"either listing builds", "b.c", prof(map[string]string{"CONFIG_C": "1"}, "CONFIG_B"), TriTrue},
		{"both listings off", "b.c", prof(nil, "CONFIG_B", "CONFIG_C"), TriFalse},
		{"one off one unknown", "b.c", prof(nil, "CONFIG_B"), TriUnknown},
		{"ifeq y with module is off", "y.c", prof(map[string]string{"CONFIG_Y_MODULE": "1"}), TriFalse},
		{"ifeq y with y", "y.c", prof(map[string]string{"CONFIG_Y": "1"}), TriTrue},
	}
	for _, c := range cases {
		got, by, _ := c.p.EvalGate(gate(c.file))
		if got != c.want {
			t.Errorf("%s: got %v (%v), want %v", c.name, got, by, c.want)
		}
	}
	// .config の m は CONFIG_X_MODULE になる
	p := NewProfile()
	p.loadConfigText("CONFIG_A=m\n# CONFIG_B is not set\n", false)
	if got, _, _ := p.EvalGate(gate("a.c")); got != TriTrue {
		t.Errorf(".config m: got %v", got)
	}
}

func TestSplitMkAssign(t *testing.T) {
	cases := map[string][2]string{
		"obj-y += a.o":                        {"obj-y", " a.o"},
		"obj-$(subst m,y,$(CONFIG_X)) += a.o": {"obj-$(subst m,y,$(CONFIG_X))", " a.o"},
		"ext4-y\t:= a.o":                      {"ext4-y", " a.o"},
		"export FOO=1":                        {"FOO", "1"},
		"x.o: y.h":                            {"", ""},
		"$(obj)/foo.o: FORCE":                 {"", ""},
	}
	for in, want := range cases {
		l, r, _ := splitMkAssign(in)
		if l != want[0] || r != want[1] {
			t.Errorf("%q: got %q %q, want %q %q", in, l, r, want[0], want[1])
		}
	}
}

// 並びの変数（mm/Makefile の mmu-$(CONFIG_MMU) += x.o と obj-y := ... $(mmu-y)）は、
// その変数を並べた行の条件の下で、CONFIG_MMU=y のときだけ。部品の名前（mmu.o）は探さない。
// 上のディレクトリのビルドのファイルが無いと、Unread にそこを入れる
func TestKbuildVariableList(t *testing.T) {
	root := kbuildTree(t, map[string]string{
		"mm/Makefile": `ifdef CONFIG_64BIT
mmu-$(CONFIG_MMU) += mseal.o
endif
mmu-y += nommu.o
obj-y := filemap.o $(mmu-y)
hp-$(CONFIG_HOTPLUG) += hotplug.o
obj-$(CONFIG_X) += ${hp-y}
`,
		"mm/mseal.c": "", "mm/nommu.c": "", "mm/hotplug.c": "",
		"net/ipv4/Makefile": "obj-y += tcp.o\n",
		"net/ipv4/tcp.c":    "",
		"Makefile":          "core-y += mm/\n",
	})
	k := NewKbuildReader(root)
	cases := map[string]string{
		"mm/mseal.c":   "CONFIG_64BIT && CONFIG_MMU=y",
		"mm/nommu.c":   "",
		"mm/hotplug.c": "CONFIG_X | CONFIG_HOTPLUG=y",
	}
	for rel, want := range cases {
		if got := gateConds(k.Gate(filepath.Join(root, filepath.FromSlash(rel)))); got != want {
			t.Errorf("%s: got %q, want %q", rel, got, want)
		}
	}
	g := k.Gate(filepath.Join(root, "net", "ipv4", "tcp.c"))
	if g == nil || len(g.Unread) != 1 || g.Unread[0] != "net/" || !strings.Contains(g.Stop, "net/ has no Makefile or Kbuild in the tree, so whether it builds") || strings.Contains(g.Stop, "top-level directory net/") {
		t.Errorf("net/ipv4/tcp.c: %+v", g)
	}
}
