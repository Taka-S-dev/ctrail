package engine

import (
	"context"
	"strings"
	"testing"
)

func TestImpactCloseNames(t *testing.T) {
	got := closeNames("__lock_task_sighand", []string{"lock_task_sighand", "unlock_task_sighand", "task_lock", "sighand_cachep"})
	if len(got) != 2 || got[0] != "lock_task_sighand" || got[1] != "unlock_task_sighand" {
		t.Errorf("want lock_task_sighand then unlock_task_sighand, got %v", got)
	}
	if got := closeNames("heap_insrt", []string{"heap_insert", "heap_delete"}); len(got) != 1 || got[0] != "heap_insert" {
		t.Errorf("want heap_insert, got %v", got)
	}
}

// 索引に無い名前は、呼び出し元を探し回らずに「無い」と近い名前を言う。
func TestImpactNoSuchName(t *testing.T) {
	e := visTree(t, IndexOptions{Gtags: true, Ctags: true}, map[string]string{
		"s.c": "struct sbi {\n\tint s_max_to_scan;\n\tint s_min_to_scan;\n};\n" +
			"int scan(struct sbi *s) { return s->s_max_to_scan; }\n" +
			"int heap_insert(int x) { return x; }\n" +
			"int main(void) { return heap_insert(1); }\n",
	})
	ctx := context.Background()
	r, err := e.Impact(ctx, ImpactOptions{Word: "s_max_to_scn", Type: "sbi"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 0 || !strings.Contains(r.Hint, "struct sbi has no member s_max_to_scn") || !strings.Contains(r.Hint, "close members: s_max_to_scan") {
		t.Errorf("want no member with s_max_to_scan suggested, got %d funcs, hint %q", r.Total, r.Hint)
	}
	r, err = e.Impact(ctx, ImpactOptions{Word: "heap_insrt"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 0 || !strings.Contains(r.Hint, "no symbol named heap_insrt") || !strings.Contains(r.Hint, "close names: heap_insert") {
		t.Errorf("want no symbol with heap_insert suggested, got hint %q", r.Hint)
	}
	// 在る名前はふつうに辿る
	r, err = e.Impact(ctx, ImpactOptions{Word: "heap_insert"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 1 {
		t.Errorf("want main reached, got %+v", r.Levels)
	}
}
