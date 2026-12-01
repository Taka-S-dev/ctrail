package engine

import (
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 呼び出し元の 1 行が、本当に呼び出し（や、呼び出しにつながる登録）なのかの見分け。

// teardownWords は、関数の名前の語のうち、渡したものを外す・消す関数を表すもの。
// unregister_filesystem(&ext4_fs_type) は登録の反対で、ext4_fs_type に入れた関数を呼ぶ道には
// ならない。語の頭で見る（unregisterFoo、del_timer、list_del、remove_proc_entry）。
var teardownWords = []string{"unregister", "deregister", "unreg", "dereg", "uninstall", "unhook", "unset",
	"unbind", "detach", "destroy", "remove", "delete"}

// teardownExact は、それだけで語になっているときに外すことを表す短い語。
var teardownExact = map[string]bool{"del": true, "rm": true, "unload": true, "cancel": true}

// isTeardownName は fn が渡したものを外す・消す関数の名前に見えるか。
func isTeardownName(fn string) bool {
	for _, part := range strings.Split(fn, "_") {
		p := strings.ToLower(part)
		if teardownExact[p] {
			return true
		}
		for _, w := range teardownWords {
			if strings.HasPrefix(p, w) {
				return true
			}
		}
	}
	return false
}

// teardownPass は、呼び出し元の行 n（と同じ関数の中のほかの行）が全部、word を外す関数へ
// 渡しているだけなら、その関数の名前を返す（1 つでも別の使い方があれば空）。
func teardownPass(abs string, n *CallerNode, word string) string {
	fnAt := func(text string, line int) string {
		g, _, ok := passedAt(text, word)
		if !ok {
			g, _, ok = passedAt(callTextAround(abs, line), word)
		}
		if !ok || !isTeardownName(g) {
			return ""
		}
		return g
	}
	g := fnAt(n.Text, n.CallLine)
	if g == "" {
		return ""
	}
	for _, m := range n.MoreCalls {
		if fnAt(m.Text, m.CallLine) == "" {
			return ""
		}
	}
	return g
}

// callsMember は abs の line 行を囲む関数の本体が、メンバー member を関数として呼んでいるか
// （`ce->cb->report(`、`ops.report(`、`(*x->report)(`）。関数の範囲が分からなければ true
// （外さない）。
func callsMember(abs string, line int, member string) bool {
	lines, err := search.CachedLines(abs)
	if err != nil {
		return true
	}
	var fr search.FuncRange
	found := false
	for _, r := range search.CachedFunctionRanges(abs) {
		if r.Start <= line && line <= r.End {
			fr, found = r, true
		}
	}
	if !found {
		return true
	}
	re := regexp.MustCompile(`(?:->|\.)\s*` + regexp.QuoteMeta(member) + `\s*\)?\s*\(`)
	code := search.CodeLines(lines)
	for i := fr.Start; i <= fr.End && i <= len(code); i++ {
		if re.MatchString(code[i-1]) {
			return true
		}
	}
	return false
}
