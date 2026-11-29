package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 小さなツリー: app/main.c → net/rx.c。rx_read は関数ポインタの表にも入っている。
var treeFiles = map[string]string{
	"net/rx.h": `#define RX_IDLE 0
#define RX_BUSY 1
int rx_read(int len);
int rx_dispatch(int len);
`,
	"net/rx.c": `#include "rx.h"

static int rx_state;

struct ops { int (*read)(int); };

int rx_parse(int len)
{
    if (len == 0)
        return -1;
    rx_state = RX_BUSY;
    return len * 2;
}

int rx_read(int len)
{
    int n = rx_parse(len);
#ifdef RX_DEBUG
    printf("n=%d\n", n);
#endif
    rx_state = RX_IDLE;
    return n;
}

static struct ops rx_ops = { .read = rx_read };

int rx_dispatch(int len)
{
    return rx_ops.read(len);
}
`,
	// 複数行の初期化子に入った関数（curl の Curl_handler のような形）
	"net/tx.c": `struct ops { int (*read)(int); };

int tx_send(int n)
{
    return n;
}

static const struct ops tx_ops = {
    .read = tx_send,
};
`,
	// 位置で並べた表（openssl の BIO_METHOD のような形）。ディレクトリ付きの #include も
	"net/pos.c": `#include "../net/rx.h"

struct ops;

int pos_read(int n)
{
    return n + 1;
}

static const struct ops pos_ops = {
    pos_read,
};
`,
	// 関数形式のマクロと、標準の名前（NULL）・ツリーに無い名前を使うマクロ
	"net/mode.h": `#define RX_SET_MODE(ctx, op) \
	rx_ctrl((ctx), 33, (op), NULL)
#define RX_NO_ARGS() rx_ctrl(0, 0, 0, NULL)
#define RX_USES_CFG (RX_CFG_MISSING | (NULL != 0))
`,
	"app/main.c": `#include "../net/rx.h"

static int handle(int len)
{
    return rx_read(len);
}

int main(void)
{
    handle(3);
    return rx_dispatch(4);
}
`,
}

// indexedTree は索引付きのツリーを作る。gtags か ctags が無ければ飛ばす。
func indexedTree(t *testing.T) *Engine {
	t.Helper()
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	if _, _, ok := findCtagsBin(); !ok {
		t.Skip("ctags is not installed")
	}
	root := t.TempDir()
	for name, body := range treeFiles {
		p := filepath.Join(root, filepath.FromSlash(name))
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
	r := e.Index(context.Background(), IndexOptions{Gtags: true, Ctags: true}, nil)
	for _, s := range r.Steps {
		if !s.OK {
			t.Fatalf("%s index failed: %s", s.Index, s.Message)
		}
	}
	return e
}

func TestTreeQueries(t *testing.T) {
	e := indexedTree(t)
	ctx := context.Background()

	t.Run("def sorts func first and uses root-relative paths", func(t *testing.T) {
		r, err := e.Definition(ctx, "rx_read", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Hits) == 0 || r.Hits[0].File != "net/rx.c" || r.Hits[0].Line != 15 || r.Hits[0].Kind != "func" {
			t.Fatalf("want net/rx.c:15 func first, got %+v", r.Hits)
		}
	})

	t.Run("def of an unknown name explains itself", func(t *testing.T) {
		r, err := e.Definition(ctx, "no_such_name", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Hits) != 0 || r.Hint == "" {
			t.Fatalf("want no hits and a hint, got %+v", r)
		}
	})

	t.Run("callers walks up and stops at a pointer table", func(t *testing.T) {
		r, err := e.Callers(ctx, "rx_parse", "", "", 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Callers) != 1 || r.Callers[0].Func != "rx_read" {
			t.Fatalf("want rx_read as the only direct caller, got %+v", r.Callers)
		}
		var names []string
		for _, c := range r.Callers[0].Callers {
			names = append(names, c.Func)
		}
		if !contains(names, "handle") {
			t.Errorf("want handle above rx_read, got %v", names)
		}
	})

	t.Run("callers follow a pointer table by its name", func(t *testing.T) {
		r, err := e.Callers(ctx, "rx_read", "", "", 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range r.Callers {
			if c.Func != "rx_ops" {
				continue
			}
			if !c.Table || len(c.Callers) == 0 || c.Callers[0].Func != "rx_dispatch" {
				t.Fatalf("want rx_ops as a table leading to rx_dispatch, got %+v", c)
			}
			return
		}
		t.Fatalf("want rx_ops among the callers, got %+v", r.Callers)
	})

	t.Run("callees keeps functions and splits pointer calls", func(t *testing.T) {
		r, err := e.Callees(ctx, CalleesOptions{Word: "rx_dispatch"})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Indirect) != 1 || r.Indirect[0].Name != "read" {
			t.Fatalf("want one call through rx_ops.read, got %+v", r.Indirect)
		}
		r, err = e.Callees(ctx, CalleesOptions{Word: "rx_read"})
		if err != nil {
			t.Fatal(err)
		}
		var follow []string
		for _, c := range r.Callees {
			if c.Follow {
				follow = append(follow, c.Name)
			}
		}
		if len(follow) != 1 || follow[0] != "rx_parse" {
			t.Errorf("want only rx_parse worth following (printf is trivial), got %v", follow)
		}
	})

	t.Run("path joins both ends", func(t *testing.T) {
		r, err := e.Path(ctx, "main", "rx_parse", 0, "")
		if err != nil {
			t.Fatal(err)
		}
		var chain []string
		for _, s := range r.Path {
			chain = append(chain, s.Func)
		}
		if !r.Found || strings.Join(chain, ">") != "main>handle>rx_read>rx_parse" {
			t.Fatalf("want main>handle>rx_read>rx_parse, got found=%v %v", r.Found, chain)
		}
	})

	t.Run("impact of a function climbs callers", func(t *testing.T) {
		r, err := e.Impact(ctx, ImpactOptions{Word: "rx_parse", Depth: 3})
		if err != nil {
			t.Fatal(err)
		}
		all := impactNames(r)
		for _, want := range []string{"rx_read", "handle", "main"} {
			if !contains(all, want) {
				t.Errorf("want %s in the impact, got %v", want, all)
			}
		}
		// 表は段の中に表として出て、表を使う所（rx_ops.read(len)）はその先の段として辿る。
		// 辿っている所を「辿っていない登録」に重ねない
		if r.Tables() == 0 || !contains(all, "rx_dispatch") {
			t.Errorf("want the rx_ops table and rx_dispatch beyond it, got %v", all)
		}
		for _, g := range r.Registrations {
			if g.Name == "rx_ops" {
				t.Errorf("a use of the table is followed, not a registration: %+v", g)
			}
		}
	})

	t.Run("a multi-line pointer table is a table, not a caller", func(t *testing.T) {
		c, err := e.Callers(ctx, "tx_send", "", "", 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Callers) != 1 || c.Callers[0].Func != "tx_ops" || !c.Callers[0].Table || c.Callers[0].Stop != "unused_table" {
			t.Fatalf("want tx_ops as an unused table (not an entry), got %+v", c.Callers)
		}
		r, err := e.Impact(ctx, ImpactOptions{Word: "tx_send", Depth: 2})
		if err != nil {
			t.Fatal(err)
		}
		if r.Tables() != 1 || r.Total != 1 {
			t.Fatalf("want one table and nothing else, got %+v", r.Levels)
		}
		f := r.Levels[0].Funcs[0]
		if !f.Table || f.Entry || f.PointerOnly {
			t.Errorf("want tx_ops marked as a table only (not an entry), got %+v", f)
		}
		if len(r.Registrations) != 0 {
			t.Errorf("want the table not repeated as a registration, got %+v", r.Registrations)
		}
	})

	t.Run("a one-line pointer table is followed to the code using it", func(t *testing.T) {
		r, err := e.Impact(ctx, ImpactOptions{Word: "rx_read", Depth: 2})
		if err != nil {
			t.Fatal(err)
		}
		var table *ImpactFunc
		for i := range r.Levels[0].Funcs {
			if r.Levels[0].Funcs[i].Func == "rx_ops" {
				table = &r.Levels[0].Funcs[i]
			}
		}
		if table == nil || !table.Table {
			t.Fatalf("want rx_ops as a table at depth 1, got %+v", r.Levels)
		}
		if !contains(impactNames(r), "rx_dispatch") {
			t.Errorf("want rx_dispatch reached through the table, got %v", impactNames(r))
		}
	})

	t.Run("members and macro values", func(t *testing.T) {
		m, err := e.Members(ctx, "ops")
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Fields) != 1 || m.Fields[0].Name != "read" || !m.Fields[0].FuncPtr {
			t.Fatalf("want ops.read as a function pointer, got %+v", m)
		}
		v, err := e.Macros(ctx, []string{"RX_BUSY", "rx_parse"})
		if err != nil {
			t.Fatal(err)
		}
		if v[0].Value != "1" || v[1].Value != "" || v[1].Hint == "" {
			t.Fatalf("want RX_BUSY=1 and no value for a function, got %+v", v)
		}
		// 関数形式のマクロは値の代わりに定義を返し、足りない名前の手掛かりを出さない
		v, err = e.Macros(ctx, []string{"RX_SET_MODE", "RX_NO_ARGS", "RX_USES_CFG"})
		if err != nil {
			t.Fatal(err)
		}
		if f := v[0]; !f.Function || strings.Join(f.Params, ",") != "ctx,op" || !strings.Contains(f.Body, "rx_ctrl((ctx), 33, (op), NULL)") || f.Hint != "" {
			t.Errorf("want RX_SET_MODE shown as a function-like macro, got %+v", f)
		}
		if f := v[1]; !f.Function || len(f.Params) != 0 || f.Hint != "" {
			t.Errorf("want RX_NO_ARGS shown as a function-like macro with no parameters, got %+v", f)
		}
		if h := v[2].Hint; !strings.Contains(h, "RX_CFG_MISSING") || strings.Contains(h, "NULL") {
			t.Errorf("want only RX_CFG_MISSING named as missing, got %q", h)
		}
	})

	t.Run("targets reads tables by name and by position", func(t *testing.T) {
		r, err := e.Targets(ctx, TargetsOptions{Member: "read", Struct: "ops"})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]Target{}
		for _, x := range r.Targets {
			got[x.Func] = x
		}
		if len(got["rx_read"].At) == 0 || len(got["tx_send"].At) == 0 {
			t.Errorf("want rx_read and tx_send set by name, got %+v", r.Targets)
		}
		if p := got["pos_read"]; len(p.ByPosition) != 1 || p.Def == nil || p.Def.File != "net/pos.c" {
			t.Errorf("want pos_read found by position with its definition, got %+v", p)
		}
	})

	t.Run("targets and typeof from the line of an indirect call", func(t *testing.T) {
		ty, err := e.TypeOf(ctx, "net/rx.c", 29, "rx_ops")
		if err != nil {
			t.Fatal(err)
		}
		if ty.Struct != "ops" {
			t.Fatalf("want rx_ops typed as struct ops, got %+v", ty)
		}
		r, err := e.Targets(ctx, TargetsOptions{File: "net/rx.c", Line: 29})
		if err != nil {
			t.Fatal(err)
		}
		// 受け手は名前の付いた表そのもの（rx_ops.read）なので、その表に入っている rx_read だけに届く
		if r.Member != "read" || r.Struct != "ops" || r.Receiver != "rx_ops" || r.Table != "rx_ops" ||
			len(r.Targets) != 1 || r.Targets[0].Func != "rx_read" {
			t.Fatalf("want only rx_read, the function held by the table rx_ops, got %+v", r)
		}
	})

	t.Run("callees on a range of lines", func(t *testing.T) {
		r, err := e.Callees(ctx, CalleesOptions{File: "net/rx.c", Line: 15, EndLine: 18})
		if err != nil {
			t.Fatal(err)
		}
		if r.Caller != "rx_read" || len(r.Callees) != 1 || r.Callees[0].Name != "rx_parse" {
			t.Fatalf("want only rx_parse, called from rx_read, got %+v", r)
		}
	})

	t.Run("includes and includers", func(t *testing.T) {
		r, err := e.Includers(ctx, "net/rx.h", 2)
		if err != nil {
			t.Fatal(err)
		}
		if r.Total != 3 || r.Sources != 3 {
			t.Fatalf("want rx.c, pos.c and main.c (\"../net/rx.h\") as includers, got %+v", r)
		}
		i, err := e.Includes(ctx, "app/main.c", 1)
		if err != nil {
			t.Fatal(err)
		}
		if i.Total != 1 || i.Levels[0].Files[0] != "net/rx.h" {
			t.Fatalf("want app/main.c to include net/rx.h, got %+v", i)
		}
	})

	t.Run("grouped refs keep root-relative paths under --dir", func(t *testing.T) {
		r, err := e.GroupReferences(ctx, RefOptions{Word: "rx_state", Group: "file", Dir: "net"})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Groups) != 1 || r.Groups[0].Key != "net/rx.c" {
			t.Fatalf("want one group keyed net/rx.c, got %+v", r.Groups)
		}
	})

	t.Run("impact of a macro starts from the functions using it", func(t *testing.T) {
		r, err := e.Impact(ctx, ImpactOptions{Word: "RX_BUSY", Depth: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Levels) == 0 || len(r.Levels[0].Funcs) != 1 || r.Levels[0].Funcs[0].Func != "rx_parse" {
			t.Fatalf("want rx_parse as the only user of RX_BUSY, got %+v", r.Levels)
		}
		if !contains(impactNames(r), "rx_read") {
			t.Errorf("want rx_read at depth 2, got %v", impactNames(r))
		}
	})

	t.Run("refs with assign keeps writes only", func(t *testing.T) {
		r, err := e.References(ctx, RefOptions{Word: "rx_state", Assign: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Refs) != 2 {
			t.Fatalf("want the two writes, got %+v", r.Refs)
		}
	})

	t.Run("body and ifdef", func(t *testing.T) {
		b, err := e.FuncBody(ctx, BodyOptions{Word: "rx_read"})
		if err != nil {
			t.Fatal(err)
		}
		if b.Start != 15 || b.End != 23 {
			t.Errorf("want rx_read at 15-23, got %d-%d", b.Start, b.End)
		}
		ifd, err := e.Ifdef(context.Background(), "net/rx.c", 19)
		if err != nil {
			t.Fatal(err)
		}
		if !ifd.Guarded || ifd.Frames[0].Condition != "RX_DEBUG" {
			t.Errorf("want line 19 under #ifdef RX_DEBUG, got %+v", ifd)
		}
	})

	t.Run("status sees fresh indexes", func(t *testing.T) {
		s := e.Status()
		if !s.Gtags.Indexed || s.Gtags.Stale || !s.Ctags.Indexed {
			t.Errorf("want both indexes present and fresh, got %+v", s)
		}
	})
}

func impactNames(r ImpactResult) []string {
	var out []string
	for _, lv := range r.Levels {
		for _, f := range lv.Funcs {
			out = append(out, f.Func)
		}
	}
	return out
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestRelAndAbs(t *testing.T) {
	root := t.TempDir()
	e := &Engine{Root: root}
	if got := e.Rel(filepath.Join(root, "a", "b.c")); got != "a/b.c" {
		t.Errorf("Rel inside root = %q", got)
	}
	if got := e.Abs("a/b.c"); got != filepath.Join(root, "a", "b.c") {
		t.Errorf("Abs relative = %q", got)
	}
	outside := filepath.Dir(root)
	if got := e.Rel(filepath.Join(outside, "x.c")); !strings.HasSuffix(got, "/x.c") || strings.HasPrefix(got, "..") {
		t.Errorf("Rel outside root should stay absolute, got %q", got)
	}
}

func TestInCallerSubtree(t *testing.T) {
	cases := []struct {
		def, caller string
		want        bool
	}{
		{"fs/ceph/super.c", "fs/ceph/quota.c", true},
		{"fs/ceph/include/h.h", "fs/ceph/quota.c", true},
		{"fs/ceph/super.c", "fs/ceph/sub/x.c", true},
		{"fs/btrfs/super.c", "fs/ceph/quota.c", false},
		{"main.c", "fs/ceph/quota.c", false},
		{"fs/ceph/super.c", "", false},
	}
	for _, c := range cases {
		if got := inCallerSubtree(c.def, c.caller); got != c.want {
			t.Errorf("inCallerSubtree(%q, %q) = %v, want %v", c.def, c.caller, got, c.want)
		}
	}
}

func TestSortDefs(t *testing.T) {
	hits := []Def{
		{File: "include/x.h", Kind: "enum_member"},
		{File: "other/x.c", Kind: "func"},
		{File: "include/x.h", Kind: "define"},
		{File: "net/x.c", Kind: "func"},
	}
	sortDefs(hits, "net/caller.c")
	if hits[0].File != "net/x.c" || hits[1].File != "other/x.c" || hits[2].Kind != "define" || hits[3].Kind != "enum_member" {
		t.Errorf("unexpected order: %+v", hits)
	}
}

func TestLikelyTrivial(t *testing.T) {
	for _, n := range []string{"memcpy", "spin_lock", "le32_to_cpu", "printf", "container_of"} {
		if !likelyTrivial(n, "") {
			t.Errorf("%s should be trivial", n)
		}
	}
	for _, n := range []string{"rx_parse", "ssl3_read_bytes"} {
		if likelyTrivial(n, "") {
			t.Errorf("%s should not be trivial", n)
		}
	}
}

func TestFindRoot(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "GTAGS"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindRoot(sub); got != root {
		t.Errorf("FindRoot(%q) = %q, want %q", sub, got, root)
	}
}

// 索引を作った後に編集されたツリー。行のずれは直し、足したものは文字の検索で拾い、
// 索引を使う答えには注意を添える。
func TestStaleTree(t *testing.T) {
	e := indexedTree(t)
	ctx := context.Background()
	p := filepath.Join(e.Root, "net", "rx.c")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	edited := "/* moved */\n/* moved */\n" + string(b) + "\nint rx_new(void)\n{\n    return rx_parse(0);\n}\n"
	if err := os.WriteFile(p, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}

	if !e.IndexStale() || e.StaleWarning() == "" {
		t.Fatal("want the edited tree reported as stale")
	}
	d, err := e.Definition(ctx, "rx_parse", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Hits) != 1 || d.Hits[0].Line != 9 || !d.Hits[0].Healed || d.Hint == "" {
		t.Fatalf("want rx_parse healed to line 9 with a hint, got %+v", d)
	}
	n, err := e.Definition(ctx, "rx_new", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Hits) != 1 || n.Engine != "rg" {
		t.Fatalf("want rx_new found by the text scan, got %+v", n)
	}
	c, err := e.Callers(ctx, "rx_parse", "", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Callers {
		if s.Func == "rx_read" && s.CallLine == 19 {
			return
		}
	}
	t.Fatalf("want rx_read calling at line 19 after the drift, got %+v", c.Callers)
}

// 索引の答えには行番号の無いもの（0）や、ファイルより後ろを指すものがある。
// どちらでも落ちずに索引の値を返す。
func TestHealIndexLineOutOfRange(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.c")
	if err := os.WriteFile(p, []byte("int f(void)\n{\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, line := range []int{0, -1} {
		if to, healed, moved := healIndexLine(p, line, "int f(void)"); to != line || healed || moved {
			t.Errorf("line %d: want it returned as is, got %d healed=%v moved=%v", line, to, healed, moved)
		}
	}
	if to, _, moved := healIndexLine(p, 99, "int g(void)"); to != 99 || !moved {
		t.Errorf("want a line past the end kept and marked moved, got %d moved=%v", to, moved)
	}
	if to, healed, _ := healIndexLine(p, 99, "int f(void)"); to != 1 || !healed {
		t.Errorf("want a line past the end found again at 1, got %d healed=%v", to, healed)
	}
}
