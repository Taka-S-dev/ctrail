package search

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
	"testing"
)

// resetIncludeCaches は #include の解決で控えている表を全部捨てる（毎回作り直させる）。
func resetIncludeCaches() {
	_headerIndexMu.Lock()
	_headerIndexCache = map[string]headerIndexEntry{}
	_headerIndexMu.Unlock()
	_includeChainMu.Lock()
	_includeChainCache = map[string]includeChainEntry{}
	_includeChainMu.Unlock()
	_includersMu.Lock()
	_includersCache = map[string]includersEntry{}
	_includersMu.Unlock()
}

// includeRepeatTree は同じ名前のヘッダーが何個もある木を作り、取り込む側のファイルを返す。
func includeRepeatTree(t *testing.T) (dir string, srcs []string) {
	t.Helper()
	dir = t.TempDir()
	for _, p := range []string{
		"include/linux/types.h", "tools/include/linux/types.h", "arch/x86/include/linux/types.h",
		"include/config.h", "lib/config.h", "drivers/net/config.h", "drivers/net/sub/config.h",
		"include/net/sock.h", "tools/include/net/sock.h",
	} {
		writeMkdir(t, filepath.Join(dir, p), "\n")
	}
	for i, p := range []string{"drivers/net/a.c", "lib/b.c", "net/ipv4/c.c", "tools/x/d.c", "arch/x86/e.c"} {
		src := filepath.Join(dir, filepath.FromSlash(p))
		writeMkdir(t, src, fmt.Sprintf("#include <linux/types.h>\n#include \"config.h\"\n#include <net/sock.h>\n#include <config.h>\nint v%d;\n", i))
		srcs = append(srcs, src)
	}
	return dir, srcs
}

// #include の解決は、表を作り直しても、表の作り方の順が変わっても毎回同じ答えになる。
func TestIncludeResolutionRepeatable(t *testing.T) {
	requireRg(t)
	dir, srcs := includeRepeatTree(t)
	type snapshot struct {
		Includes  map[string][]IncludeNode
		Includers map[string][]string
		By        []IncludeNode
	}
	take := func() snapshot {
		resetIncludeCaches()
		s := snapshot{Includes: map[string][]IncludeNode{}}
		for _, src := range srcs {
			nodes, err := GetFileIncludes(src, dir)
			if err != nil {
				t.Fatal(err)
			}
			s.Includes[filepath.Base(src)] = nodes
		}
		by, err := IncludersIndex(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Includers = by
		s.By, err = GetIncludedBy(filepath.Join(dir, "include", "config.h"), dir, "")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := take()
	if got := first.Includes["a.c"]; len(got) != 3 || got[0].ID != "include/linux/types.h" || got[1].ID != "drivers/net/config.h" || got[2].ID != "include/net/sock.h" {
		t.Fatalf("a.c includes = %+v", got)
	}
	for i := 0; i < 10; i++ {
		if s := take(); !reflect.DeepEqual(s, first) {
			t.Fatalf("run %d differs:\n%+v\nfirst:\n%+v", i, s, first)
		}
	}

	// 表に入れる順を混ぜても、選ぶヘッダーは変わらない
	rels := []string{
		"include/linux/types.h", "tools/include/linux/types.h", "arch/x86/include/linux/types.h",
		"include/config.h", "lib/config.h", "drivers/net/config.h", "drivers/net/sub/config.h",
	}
	want := map[string]string{}
	base := newHeaderSuffixIndex(append([]string(nil), rels...))
	froms := []string{"", "drivers/net/a.c", "lib/b.c", "tools/x/d.c", "arch/x86/e.c", "net/ipv4/c.c"}
	for _, from := range froms {
		for _, suf := range []string{"linux/types.h", "types.h", "config.h"} {
			want[suf+"|"+from], _ = base.pick(suf, from)
		}
	}
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 50; i++ {
		order := append([]string(nil), rels...)
		r.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
		// 同じパスが2度来ても（一覧の重複）答えは変わらない
		order = append(order, order[0])
		x := newHeaderSuffixIndex(order)
		for _, from := range froms {
			for _, suf := range []string{"linux/types.h", "types.h", "config.h"} {
				if got, _ := x.pick(suf, from); got != want[suf+"|"+from] {
					t.Fatalf("order %v: pick(%q, %q) = %q, want %q", order, suf, from, got, want[suf+"|"+from])
				}
			}
		}
	}
}

// 取り消された要求が作りかけた表を残さない。残ると、その後しばらく <...> が解決できない。
func TestHeaderIndexIgnoresCancelledRequest(t *testing.T) {
	requireRg(t)
	dir, srcs := includeRepeatTree(t)
	resetIncludeCaches()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cachedHeaderSuffixIndex(ctx, dir)
	nodes, err := GetFileIncludes(srcs[0], dir)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	if want := []string{"include/linux/types.h", "drivers/net/config.h", "include/net/sock.h"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("after a cancelled request: %v, want %v", ids, want)
	}
}
