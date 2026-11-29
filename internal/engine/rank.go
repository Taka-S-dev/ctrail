package engine

import (
	"regexp"
	"strings"
)

// kindRankScore は定義の種類の有用性。func（実装）> define（マクロ）> typedef > その他。
func kindRankScore(kind string) int {
	switch kind {
	case "func":
		return 100
	case "define":
		return 50
	case "typedef":
		return 30
	}
	return 0
}

// rankDef は定義の候補の順位付け。種類 + 拡張子（.c > .h）+ 呼び出し元との
// パスの共通部分の長さ。カーネル規模では近さが一番効く。
func rankDef(kind, defFile, callerFile string) int {
	r := 0
	switch kind {
	case "func":
		r += 100
	case "define":
		r += 50
	}
	lower := strings.ToLower(defFile)
	switch {
	case hasAnySuffix(lower, ".c", ".cpp", ".cc", ".cxx"):
		r += 10
	case hasAnySuffix(lower, ".h", ".hpp", ".hh", ".hxx"):
		r += 5
	}
	if callerFile != "" {
		cs := dirSegs(callerFile)
		ds := dirSegs(defFile)
		common := 0
		for common < len(cs) && common < len(ds) && cs[common] == ds[common] {
			common++
		}
		if len(ds) == len(cs) && common == len(cs) {
			r += 1000 // 同じディレクトリ
		} else {
			r += common * 100
		}
	}
	return r
}

func hasAnySuffix(s string, suffixes ...string) bool {
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

func dirSegs(p string) []string {
	p = strings.ReplaceAll(p, "\\", "/")
	parts := strings.Split(p, "/")
	var out []string
	for _, s := range parts[:len(parts)-1] {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func dirOf(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

// inCallerSubtree は定義が呼び出し元と同じサブシステムにあるか。
// 一方のディレクトリがもう一方の中にあれば同じとみなす。
//
//	caller=fs/ceph/quota.c, def=fs/ceph/super.c      → true
//	caller=fs/ceph/quota.c, def=fs/ceph/include/h.h  → true
//	caller=fs/ceph/sub/x.c, def=fs/ceph/super.c      → true
//	caller=fs/ceph/quota.c, def=fs/btrfs/super.c     → false
func inCallerSubtree(defFile, callerFile string) bool {
	if defFile == "" || callerFile == "" {
		return false
	}
	cd := strings.ToLower(dirOf(callerFile))
	dd := strings.ToLower(dirOf(defFile))
	if cd == "" || dd == "" {
		return false
	}
	return dd == cd || strings.HasPrefix(dd, cd+"/") || strings.HasPrefix(cd, dd+"/")
}

// 汎用のプリミティブの名前。除外はせず目印だけ付け、深追いしなくてよいと分かるようにする。
// カーネル寄りだが memcpy / printk などは C 一般にも効く。
var trivialNamePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^(le|be)\d+_to_cpu(p|s)?$`),
	regexp.MustCompile(`(?i)^cpu_to_(le|be)\d+(p|s)?$`),
	regexp.MustCompile(`^(spin|raw_spin|mutex|rwlock|rwsem|down|up)_(lock|unlock|trylock|init|destroy|read|write)`),
	regexp.MustCompile(`^(atomic|atomic64|refcount|kref)_`),
	regexp.MustCompile(`^(READ_ONCE|WRITE_ONCE|smp_(mb|rmb|wmb)|barrier|likely|unlikely|container_of)$`),
	regexp.MustCompile(`^(IS_ERR|PTR_ERR|ERR_PTR|IS_ERR_OR_NULL)$`),
	regexp.MustCompile(`^(memcpy|memset|memcmp|memmove|memchr|memscan)$`),
	regexp.MustCompile(`^(strcpy|strncpy|strcmp|strncmp|strlen|strchr|strstr|strdup|strlcpy|strscpy)$`),
	regexp.MustCompile(`^(printk|pr_(emerg|alert|crit|err|warn|notice|info|debug|cont)(_client|_ratelimited)?)$`),
	regexp.MustCompile(`^(dev_(emerg|alert|crit|err|warn|notice|info|dbg))$`),
	regexp.MustCompile(`^(kmalloc|kzalloc|kfree|vmalloc|vfree|kmem_cache_(alloc|free|create))`),
	regexp.MustCompile(`^(local_irq_(enable|disable|save|restore)|preempt_(enable|disable))`),
	regexp.MustCompile(`^(rcu_(read_lock|read_unlock|dereference|assign_pointer))`),
	regexp.MustCompile(`^(min|max|min_t|max_t|clamp|clamp_t|swap|abs)$`),
	regexp.MustCompile(`^(EXPORT_SYMBOL(_GPL)?|MODULE_(LICENSE|AUTHOR|DESCRIPTION))$`),
	regexp.MustCompile(`^(malloc|calloc|realloc|free|printf|fprintf|sprintf|snprintf|puts|fputs|assert)$`),
}

var trivialPathPatterns = []*regexp.Regexp{
	regexp.MustCompile(`/kernel/locking/`),
	regexp.MustCompile(`/include/(linux|asm-generic|asm)/atomic`),
	regexp.MustCompile(`/lib/(string|printf|vsprintf|kasprintf|errno)\.c`),
}

func likelyTrivial(name, defFile string) bool {
	for _, re := range trivialNamePatterns {
		if re.MatchString(name) {
			return true
		}
	}
	if defFile != "" {
		norm := strings.ReplaceAll(defFile, "\\", "/")
		for _, re := range trivialPathPatterns {
			if re.MatchString(norm) {
				return true
			}
		}
	}
	return false
}

// nonCallableKinds は確実に呼び出せない種類。
var nonCallableKinds = map[string]bool{
	"struct": true, "union": true, "enum": true, "enumerator": true,
	"enum_member": true, "typedef": true, "member": true, "field": true,
}
