package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- ロックを取る・放す呼び出しの表 ----

// 関数の本体を読んで「どのロックを持っているか」を追うための、取る・放す呼び出しの表。
// 対にするのは、種類（class）と、ロックを指す引数の式（空白と外側の括弧を落とした文字列）。
// 同じ式でも別の種類（lock_sock(sk) と bh_lock_sock(sk)）は別のロックとして数える。
// 表に無い名前でも、*_lock / *_unlock / lock_* / unlock_* / *_trylock の形なら、名前から
// 推した取る・放すとして扱う（guessed）。ただし対になる名前（foo_lock なら foo_unlock）が
// 同じファイルのどこかで使われているときだけ。.ctrail/config.json の "locks" で足せる。

type lockOpKind int

const (
	lockAcquire lockOpKind = iota
	lockRelease
	lockTry        // 取れたかどうかを返す（戻り値で分かれる）
	lockReleaseAll // その種類のロックを全部放す（LWLockReleaseAll）
	// lockAssert は、ロックを持っていると言い切る呼び出し（lockdep_assert_held(&l)）。取りも
	// 放しもしないが、そこから先はそのロックを持っている（呼ぶ側が取っている）とみなす
	lockAssert
	// lockQuery は、ロックを持っているかを返すだけの呼び出し（LWLockHeldByMe(l)）。
	// Assert(...) / WARN_ON(!...) の中で書かれたときだけ lockAssert と同じに読む
	lockQuery
)

func (k lockOpKind) String() string {
	switch k {
	case lockRelease:
		return "release"
	case lockTry:
		return "try"
	case lockReleaseAll:
		return "release-all"
	case lockAssert, lockQuery:
		return "assert"
	}
	return "acquire"
}

// lockOp は表の1行。
type lockOp struct {
	kind  lockOpKind
	class string
	arg   int // ロックを指す引数の番号（1 始まり）。0 は引数を見ない（rcu_read_lock()）
	// zeroOK は、try で取れたときに 0 を返すこと（mutex_lock_interruptible、pthread_mutex_trylock）
	zeroOK bool
	// checked は、普通は取れるが、取れたかを返すので条件の中では try と同じに分かれること
	// （`if (pthread_rwlock_rdlock(l) != 0) return 0;`）
	checked bool
	// unlockArg と unlockValue は、その番号の引数がこの値なら放す呼び出しになること
	// （LockBuffer(buf, BUFFER_LOCK_UNLOCK)）
	unlockArg   int
	unlockValue string
	guessed     bool // 表に無く、名前の形から推した
}

type lockTable struct {
	ops map[string]lockOp
	// names は、名前の形から推すときに、対になる名前があるかを見る識別子の集合（そのファイルの
	// コード）。nil なら見ない
	names map[string]bool
	// returns は、ロックを持ったまま戻り値を返す関数（呼び出し先を読んで分かったもの）→
	// そのロックの種類。`buf = F(...)` は buf のロックを取ったことにする
	returns map[string]string
}

// withNames は、名前から推す取る・放すを、対になる名前（foo_lock なら foo_unlock）が
// names にあるものに絞った表を返す。process_spin_lock(env) のような、ロックを取らない
// 名前を拾わないため。
func (t *lockTable) withNames(names map[string]bool) *lockTable {
	return &lockTable{ops: t.ops, names: names, returns: t.returns}
}

// withReturns は、ロックを持ったまま返す関数の表を足した表を返す。
func (t *lockTable) withReturns(r map[string]string) *lockTable {
	return &lockTable{ops: t.ops, names: t.names, returns: r}
}

// builtinLockTable は、よく使われるロックの関数の表を作る。
func builtinLockTable() *lockTable {
	t := &lockTable{ops: map[string]lockOp{}}
	set := func(kind lockOpKind, class string, arg int, names ...string) {
		for _, n := range names {
			t.ops[n] = lockOp{kind: kind, class: class, arg: arg}
		}
	}
	setZero := func(class string, arg int, names ...string) {
		for _, n := range names {
			t.ops[n] = lockOp{kind: lockTry, class: class, arg: arg, zeroOK: true}
		}
	}
	// Linux の spinlock / rwlock。_irqsave は _irqrestore で放す
	for _, p := range []struct{ prefix, class string }{{"spin", "spin"}, {"raw_spin", "spin"}, {"arch_spin", "spin"}, {"read", "rwlock"}, {"write", "rwlock"}} {
		for _, s := range []struct{ lock, unlock string }{{"", ""}, {"_irq", "_irq"}, {"_irqsave", "_irqrestore"}, {"_bh", "_bh"}, {"_nested", ""}, {"_irqsave_nested", "_irqrestore"}, {"_nest_lock", ""}} {
			set(lockAcquire, p.class, 1, p.prefix+"_lock"+s.lock)
			set(lockRelease, p.class, 1, p.prefix+"_unlock"+s.unlock)
		}
		for _, s := range []string{"", "_irq", "_irqsave", "_bh"} {
			set(lockTry, p.class, 1, p.prefix+"_trylock"+s)
		}
	}
	set(lockAcquire, "mutex", 1, "mutex_lock", "mutex_lock_nested", "mutex_lock_io", "mutex_lock_nest_lock")
	setZero("mutex", 1, "mutex_lock_interruptible", "mutex_lock_killable", "mutex_lock_interruptible_nested", "mutex_lock_killable_nested")
	set(lockTry, "mutex", 1, "mutex_trylock")
	set(lockRelease, "mutex", 1, "mutex_unlock")
	set(lockAcquire, "sem", 1, "down", "down_read", "down_write", "down_read_nested", "down_write_nested")
	// down_trylock だけは取れたときに 0 を返す
	setZero("sem", 1, "down_interruptible", "down_killable", "down_timeout", "down_trylock",
		"down_read_interruptible", "down_read_killable", "down_write_killable")
	set(lockTry, "sem", 1, "down_read_trylock", "down_write_trylock")
	set(lockRelease, "sem", 1, "up", "up_read", "up_write")
	set(lockAcquire, "seqlock", 1, "write_seqlock", "write_seqlock_irqsave", "write_seqlock_irq", "write_seqlock_bh")
	set(lockRelease, "seqlock", 1, "write_sequnlock", "write_sequnlock_irqrestore", "write_sequnlock_irq", "write_sequnlock_bh")
	set(lockAcquire, "rcu", 0, "rcu_read_lock", "rcu_read_lock_bh", "rcu_read_lock_sched")
	set(lockRelease, "rcu", 0, "rcu_read_unlock", "rcu_read_unlock_bh", "rcu_read_unlock_sched")
	set(lockAcquire, "sock", 1, "lock_sock", "lock_sock_nested", "lock_sock_fast")
	set(lockRelease, "sock", 1, "release_sock", "unlock_sock_fast")
	set(lockAcquire, "bh_sock", 1, "bh_lock_sock", "bh_lock_sock_nested")
	set(lockRelease, "bh_sock", 1, "bh_unlock_sock")
	set(lockAcquire, "bh", 0, "local_bh_disable")
	set(lockRelease, "bh", 0, "local_bh_enable")
	set(lockAcquire, "preempt", 0, "preempt_disable", "preempt_disable_notrace")
	set(lockRelease, "preempt", 0, "preempt_enable", "preempt_enable_notrace", "preempt_enable_no_resched")
	set(lockAcquire, "irq", 0, "local_irq_disable", "local_irq_save")
	set(lockRelease, "irq", 0, "local_irq_enable", "local_irq_restore")
	// postgres
	set(lockAcquire, "LWLock", 1, "LWLockAcquire")
	set(lockTry, "LWLock", 1, "LWLockConditionalAcquire", "LWLockAcquireOrWait")
	set(lockRelease, "LWLock", 1, "LWLockRelease")
	t.ops["LWLockReleaseAll"] = lockOp{kind: lockReleaseAll, class: "LWLock"}
	set(lockAcquire, "SpinLock", 1, "SpinLockAcquire", "S_LOCK")
	set(lockRelease, "SpinLock", 1, "SpinLockRelease", "S_UNLOCK")
	// 対になった始め・終わりの区間も持っている状態として追う（その中で何を呼べるかが決まる）。
	// ほかの対は .ctrail/config.json の "locks" に arg 0 で足せる
	set(lockAcquire, "crit_section", 0, "START_CRIT_SECTION")
	set(lockRelease, "crit_section", 0, "END_CRIT_SECTION")
	set(lockAcquire, "interrupts_held", 0, "HOLD_INTERRUPTS")
	set(lockRelease, "interrupts_held", 0, "RESUME_INTERRUPTS")
	t.ops["LockBuffer"] = lockOp{kind: lockAcquire, class: "buffer", arg: 1, unlockArg: 2, unlockValue: "BUFFER_LOCK_UNLOCK"}
	set(lockAcquire, "buffer", 1, "LockBufferForCleanup")
	set(lockTry, "buffer", 1, "ConditionalLockBuffer", "ConditionalLockBufferForCleanup")
	set(lockRelease, "buffer", 1, "UnlockReleaseBuffer")
	checked := func(class string, zeroOK bool, names ...string) {
		for _, n := range names {
			t.ops[n] = lockOp{kind: lockAcquire, class: class, arg: 1, zeroOK: zeroOK, checked: true}
		}
	}
	// POSIX threads（取れたときに 0 を返す）
	checked("pthread_mutex", true, "pthread_mutex_lock")
	setZero("pthread_mutex", 1, "pthread_mutex_trylock", "pthread_mutex_timedlock")
	set(lockRelease, "pthread_mutex", 1, "pthread_mutex_unlock")
	checked("pthread_rwlock", true, "pthread_rwlock_rdlock", "pthread_rwlock_wrlock")
	setZero("pthread_rwlock", 1, "pthread_rwlock_tryrdlock", "pthread_rwlock_trywrlock", "pthread_rwlock_timedrdlock", "pthread_rwlock_timedwrlock")
	set(lockRelease, "pthread_rwlock", 1, "pthread_rwlock_unlock")
	checked("pthread_spin", true, "pthread_spin_lock")
	setZero("pthread_spin", 1, "pthread_spin_trylock")
	set(lockRelease, "pthread_spin", 1, "pthread_spin_unlock")
	// OpenSSL。取れたときに 1 を返し、`if (!CRYPTO_THREAD_write_lock(l)) return 0;` と書く
	checked("CRYPTO_RWLOCK", false, "CRYPTO_THREAD_write_lock", "CRYPTO_THREAD_read_lock")
	set(lockRelease, "CRYPTO_RWLOCK", 1, "CRYPTO_THREAD_unlock")
	// Windows
	set(lockAcquire, "CRITICAL_SECTION", 1, "EnterCriticalSection")
	set(lockTry, "CRITICAL_SECTION", 1, "TryEnterCriticalSection")
	set(lockRelease, "CRITICAL_SECTION", 1, "LeaveCriticalSection")
	set(lockAcquire, "SRWLOCK", 1, "AcquireSRWLockExclusive", "AcquireSRWLockShared")
	set(lockRelease, "SRWLOCK", 1, "ReleaseSRWLockExclusive", "ReleaseSRWLockShared")
	// 持っていると言い切る呼び出し（種類の分からないものは空）と、持っているかを返す呼び出し
	set(lockAssert, "", 1, "lockdep_assert_held", "lockdep_assert_held_once", "lockdep_assert_held_write",
		"lockdep_assert_held_read", "lockdep_assert_held_exclusive")
	set(lockAssert, "spin", 1, "assert_spin_locked", "assert_raw_spin_locked")
	set(lockAssert, "irq", 0, "lockdep_assert_irqs_disabled")
	set(lockAssert, "preempt", 0, "lockdep_assert_preemption_disabled")
	set(lockQuery, "", 1, "lockdep_is_held", "lockdep_is_held_type")
	set(lockQuery, "LWLock", 1, "LWLockHeldByMe", "LWLockHeldByMeInMode")
	set(lockQuery, "mutex", 1, "mutex_is_locked")
	set(lockQuery, "spin", 1, "spin_is_locked", "raw_spin_is_locked")
	set(lockQuery, "sem", 1, "rwsem_is_locked")
	return t
}

// lockConfigEntry は .ctrail/config.json の "locks" の1行。
//
//	{"locks": [{"func": "my_lock", "op": "acquire", "class": "my"},
//	           {"func": "my_unlock", "op": "release", "class": "my"},
//	           {"func": "my_trylock", "op": "try", "class": "my", "success": "zero"}]}
type lockConfigEntry struct {
	Func    string `json:"func"`
	Op      string `json:"op"`              // acquire / release / try / release-all
	Class   string `json:"class,omitempty"` // 対にする種類（既定は custom）
	Arg     *int   `json:"arg,omitempty"`   // ロックを指す引数の番号（既定 1、0 は引数を見ない）
	Success string `json:"success,omitempty"`
}

// lockTableFor は組み込みの表に、root の .ctrail/config.json の "locks" を足したもの。
// 読めない・書き方の違う行は飛ばす（ロックの表が無いことで問い合わせを止めない）。
func lockTableFor(root string) *lockTable {
	t := builtinLockTable()
	data, err := os.ReadFile(filepath.Join(search.StateDir(root), "config.json"))
	if err != nil {
		return t
	}
	var cfg struct {
		Locks []lockConfigEntry `json:"locks"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return t
	}
	for _, c := range cfg.Locks {
		if c.Func == "" {
			continue
		}
		op := lockOp{class: c.Class, arg: 1, zeroOK: c.Success == "zero"}
		if op.class == "" {
			op.class = "custom"
		}
		if c.Arg != nil && *c.Arg >= 0 {
			op.arg = *c.Arg
		}
		switch c.Op {
		case "acquire", "lock":
			op.kind = lockAcquire
		case "release", "unlock":
			op.kind = lockRelease
		case "try", "trylock":
			op.kind = lockTry
		case "release-all":
			op.kind = lockReleaseAll
		case "assert":
			op.kind = lockAssert
		default:
			continue
		}
		t.ops[c.Func] = op
	}
	return t
}

var (
	reLockGuessTry     = regexp.MustCompile(`^([A-Za-z_]\w*?)_trylock$`)
	reLockGuessUnlock  = regexp.MustCompile(`^([A-Za-z_]\w*?)_unlock$`)
	reLockGuessLock    = regexp.MustCompile(`^([A-Za-z_]\w*?)_lock$`)
	reLockGuessUnlockP = regexp.MustCompile(`^unlock_([A-Za-z_]\w*)$`)
	reLockGuessLockP   = regexp.MustCompile(`^lock_([A-Za-z_]\w*)$`)
)

// lookup は呼び出しの名前の、取る・放すの意味を返す。表に無ければ名前の形から推す。
func (t *lockTable) lookup(name string) (lockOp, bool) {
	if op, ok := t.ops[name]; ok {
		return op, true
	}
	// 持っているかを確かめるだけの名前（lockdep_assert_held、lock_is_held）は取らない
	low := strings.ToLower(name)
	if strings.Contains(low, "held") || strings.Contains(low, "assert") || strings.Contains(low, "is_") ||
		strings.HasPrefix(low, "lockdep") || strings.HasPrefix(low, "lock_acquire") || strings.HasPrefix(low, "lock_release") {
		return lockOp{}, false
	}
	guess := func(kind lockOpKind, class string, pairs ...string) (lockOp, bool) {
		if t.names != nil {
			found := false
			for _, p := range pairs {
				bare := strings.TrimLeft(p, "_")
				found = found || t.names[p] || t.names[bare] || t.names["__"+bare]
			}
			if !found {
				return lockOp{}, false
			}
		}
		// __rtnl_unlock は rtnl_lock と対（下線の付いた版は中身だけの別名）
		return lockOp{kind: kind, class: strings.TrimLeft(class, "_"), arg: 1, guessed: true}, true
	}
	if m := reLockGuessTry.FindStringSubmatch(name); m != nil {
		return guess(lockTry, m[1], m[1]+"_unlock")
	}
	if m := reLockGuessUnlock.FindStringSubmatch(name); m != nil {
		return guess(lockRelease, m[1], m[1]+"_lock", m[1]+"_trylock")
	}
	if m := reLockGuessLock.FindStringSubmatch(name); m != nil {
		return guess(lockAcquire, m[1], m[1]+"_unlock")
	}
	if m := reLockGuessUnlockP.FindStringSubmatch(name); m != nil {
		return guess(lockRelease, m[1], "lock_"+m[1])
	}
	if m := reLockGuessLockP.FindStringSubmatch(name); m != nil {
		return guess(lockAcquire, m[1], "unlock_"+m[1])
	}
	return lockOp{}, false
}

// guardClass は guard(TYPE) / scoped_guard(TYPE, ...) の TYPE を、表の種類にそろえる。
func guardClass(typ string) string {
	switch {
	case strings.HasPrefix(typ, "spinlock"), strings.HasPrefix(typ, "raw_spinlock"):
		return "spin"
	case strings.HasPrefix(typ, "mutex"):
		return "mutex"
	case strings.HasPrefix(typ, "rwsem"):
		return "sem"
	case strings.HasPrefix(typ, "read_lock"), strings.HasPrefix(typ, "write_lock"):
		return "rwlock"
	case strings.HasPrefix(typ, "rcu"):
		return "rcu"
	case strings.HasPrefix(typ, "preempt"):
		return "preempt"
	case strings.HasPrefix(typ, "irq"):
		return "irq"
	}
	return typ
}

// lockExpr はロックを指す引数の式を、対にするための形にそろえる（空白と、全体を包む
// 括弧と、& の直後の括弧を落とす）。
func lockExpr(arg string) string {
	s := strings.Join(strings.Fields(arg), "")
	for {
		u := unwrapParens(s)
		if u == s {
			break
		}
		s = u
	}
	if strings.HasPrefix(s, "&(") {
		if u := unwrapParens(s[1:]); u != s[1:] {
			s = "&" + u
		}
	}
	return s
}

// lockName は種類と式から、表示に使うロックの名前を作る（`&sk->sk_lock (spin)`、`rcu`）。
// 持っていると言い切った（lockdep_assert_held）ロックの種類は頭に = が付いていて、
// `&zone->lock (asserted)`、`lock (LWLock, asserted)` と書く。
func lockName(class, expr string) string {
	if c, ok := strings.CutPrefix(class, lkAssertMark); ok {
		switch {
		case c == "":
			class = "asserted"
		case expr == "":
			return c + " (asserted)"
		default:
			class = c + ", asserted"
		}
	}
	if expr == "" {
		return class
	}
	return expr + " (" + class + ")"
}

// lkAssertMark は、持っていると言い切った（取ったのを見たのではない）ロックの種類の頭の印。
const lkAssertMark = "="

// reLkAssertWrap は、持っているかを返す呼び出し（LWLockHeldByMe）を、持っていると言い切る
// 形で包んだ文の頭（`Assert(`、`WARN_ON(!`）。
var reLkAssertWrap = regexp.MustCompile(`^(?:(?:Assert|AssertState|AssertArg|lockdep_assert)\(+|(?:WARN_ON|WARN_ON_ONCE|WARN|BUG_ON|RCU_LOCKDEP_WARN)\(+!\(*)$`)
