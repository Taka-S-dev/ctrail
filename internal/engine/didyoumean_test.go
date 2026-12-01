package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditDistanceCountsSwaps(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"setpu", "setup", 1},
		{"heap_insrt", "heap_insert", 1},
		{"abc", "abc", 0},
		{"abc", "xyz", 3},
	}
	for _, c := range cases {
		if got := editDistance(c.a, c.b, 5); got != c.want {
			t.Errorf("editDistance(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// 見つからない名前には、綴りの近い名前と前の _ だけが違う名前を、近い順に示す。
// 短い語（heap）が名前に含まれるだけでは示さない。
func TestCloseNames(t *testing.T) {
	e := &Engine{Root: t.TempDir()}
	from := []string{"heap", "heap_insert", "heap_inplace_lock", "lock_task_sighand", "setup", "setup_arg"}
	if got := strings.Join(e.closeNames("heap_insrt", from, 5), ","); got != "heap_insert" {
		t.Errorf("heap_insrt: %q", got)
	}
	if got := strings.Join(e.closeNames("__lock_task_sighand", from, 5), ","); got != "lock_task_sighand" {
		t.Errorf("__lock_task_sighand: %q", got)
	}
	if got := strings.Join(e.closeNames("setpu", from, 5), ","); got != "setup" {
		t.Errorf("setpu: %q", got)
	}
}

// 名前の順に並んだ tags からは、頭の文字で引く（ファイル全体は読まない）。
func TestCloseNamesFromSortedTags(t *testing.T) {
	root := t.TempDir()
	tags := "!_TAG_FILE_SORTED\t1\t/0=unsorted, 1=sorted, 2=foldcase/\n" +
		"heap_getnext\ta.c\t/^heap_getnext(void)$/;\"\tf\n" +
		"heap_insert\ta.c\t/^heap_insert(void)$/;\"\tf\n" +
		"heap_insert\tb.c\t/^heap_insert(void)$/;\"\tf\n" +
		"other\ta.c\t/^other(void)$/;\"\tf\n"
	if err := os.WriteFile(filepath.Join(root, "tags"), []byte(tags), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &Engine{Root: root}
	if got := strings.Join(e.closeNames("heap_insrt", nil, 5), ","); got != "heap_insert" {
		t.Errorf("got %q", got)
	}
}
