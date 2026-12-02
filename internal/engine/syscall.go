package engine

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// syscall.go はシステムコールの別名（`sys_madvise`、`__x64_sys_madvise`、`__do_sys_madvise`、
// `SYSCALL_DEFINE3(madvise)`、oops に出る名前）を、`SYSCALL_DEFINEn(madvise, ...) {` で書いた
// 本体に当てる。その関数は名前を貼り合わせて作られるので、索引にはマクロの名前でしか
// 載っていない。

var (
	// reSyscallAlias は呼び出し規約ごとの前置き（__x64_sys_、__se_sys_、__do_sys_ など）と
	// compat_ の付いたシステムコールの関数の名前。
	reSyscallAlias = regexp.MustCompile(`^(?:__[a-z0-9]+_)?(?:__)?(compat_)?sys_([A-Za-z_]\w*)$`)
	// reSyscallMacro は `SYSCALL_DEFINE3(madvise)`、`SYSCALL_DEFINE3(madvise, ...)` の形の名前。
	reSyscallMacro = regexp.MustCompile(`^((?:COMPAT_)?SYSCALL_DEFINE[0-6])\s*\(\s*([A-Za-z_]\w*)`)
)

// syscallName は word がシステムコールの別名なら、その名前と compat かを返す。
func syscallName(word string) (name string, compat, ok bool) {
	if m := reSyscallMacro.FindStringSubmatch(word); m != nil {
		return m[2], strings.HasPrefix(m[1], "COMPAT_"), true
	}
	if m := reSyscallAlias.FindStringSubmatch(word); m != nil {
		return m[2], m[1] != "", true
	}
	return "", false, false
}

// syscallDefs は word がシステムコールの別名なら、`SYSCALL_DEFINEn(name, ...)` の行を
// 関数の定義として返す（索引の SYSCALL_DEFINEn の関数の欄から選ぶ）。
func (e *Engine) syscallDefs(word string) []search.DefHit {
	name, compat, ok := syscallName(word)
	if !ok || !search.CtagsIndexed(e.Root) {
		return nil
	}
	prefix := "SYSCALL_DEFINE"
	if compat {
		prefix = "COMPAT_SYSCALL_DEFINE"
	}
	re := regexp.MustCompile(`^\s*` + prefix + `[0-6]\s*\(\s*` + regexp.QuoteMeta(name) + `\s*[,)]`)
	var out []search.DefHit
	for n := 0; n <= 6; n++ {
		hits, _ := search.CtagsFindDefinitions(prefix+strconv.Itoa(n), e.Root)
		for _, h := range hits {
			if h.Kind == "func" && re.MatchString(h.Text) {
				out = append(out, h)
			}
		}
	}
	return out
}
