package search

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 索引に入るディレクトリ（build/）の編集は古いと言い、入らない隠しフォルダ（.history/）の
// 編集は数えない。GRTAGS だけを書き直す更新の後は、古くないと言う
func TestStaleFollowsWhatTheIndexCovers(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-time.Hour)
	write := func(rel string, at time.Time) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("int x;\n"), 0o644)
		os.Chtimes(p, at, at)
	}
	write("GTAGS", old)
	write("GRTAGS", old)
	write("GPATH", old)
	write("a.c", old.Add(-time.Minute))

	write(".history/a_1.c", time.Now())
	if newer, _ := gtagsSourcesNewerThanIndex(dir); newer {
		t.Error("an edit under .history made the index stale")
	}
	write("build/gen.c", time.Now())
	if newer, _ := gtagsSourcesNewerThanIndex(dir); !newer {
		t.Error("an edit under build/ was not noticed")
	}
	// global -u が GRTAGS だけを書き直した
	write("GRTAGS", time.Now().Add(time.Second))
	if newer, _ := gtagsSourcesNewerThanIndex(dir); newer {
		t.Error("still stale after the index was updated")
	}
}
