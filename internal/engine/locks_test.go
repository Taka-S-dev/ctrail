package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// locksOf は src（1 行目が関数の始まり）のロックを追った結果を返す。
func locksOf(src string) LocksResult {
	lines := strings.Split(src, "\n")
	return lockScan(search.CodeLines(lines), 1, len(lines), builtinLockTable()).result()
}

func exitsString(r LocksResult) string {
	var out []string
	for _, x := range r.Exits {
		out = append(out, fmt.Sprintf("%d:%s", x.Line, strings.Join(x.Held, ",")))
	}
	return strings.Join(out, " ")
}

func callHeld(r LocksResult, fn string) string {
	for _, c := range r.Calls {
		if c.Func == fn {
			return strings.Join(c.Held, ",")
		}
	}
	return ""
}

func TestLocksExits(t *testing.T) {
	cases := []struct {
		name, src, exits string
	}{
		{"early return under lock", `int f(struct s *s)
{
	spin_lock(&s->lock);
	if (s->dead)
		return -1;
	s->n++;
	spin_unlock(&s->lock);
	return 0;
}`, "5:&s->lock (spin)"},
		{"goto unlock", `int f(struct s *s)
{
	int err = 0;
	mutex_lock(&s->m);
	if (!s->ok) {
		err = -EINVAL;
		goto out;
	}
	work(s);
out:
	mutex_unlock(&s->m);
	return err;
}`, ""},
		{"goto skipping the unlock", `int f(struct s *s)
{
	mutex_lock(&s->m);
	if (bad(s))
		goto out;
	mutex_unlock(&s->m);
out:
	return 0;
}`, "8:&s->m (mutex)?"},
		{"nested locks released in order", `void f(struct a *a, struct b *b)
{
	spin_lock_irqsave(&a->lock, flags);
	spin_lock(&b->lock);
	if (x)
		return;
	spin_unlock(&b->lock);
	spin_unlock_irqrestore(&a->lock, flags);
}`, "6:&a->lock (spin),&b->lock (spin)"},
		{"trylock failure returns", `int f(struct s *s)
{
	if (!spin_trylock(&s->lock))
		return -EBUSY;
	s->n++;
	spin_unlock(&s->lock);
	return 0;
}`, ""},
		{"interruptible lock with result in a variable", `int f(struct s *s)
{
	int ret = mutex_lock_interruptible(&s->m);
	if (ret)
		return ret;
	s->n++;
	mutex_unlock(&s->m);
	return 0;
}`, ""},
		{"openssl lock that may fail", `int f(CRYPTO_RWLOCK *lock)
{
	if (!CRYPTO_THREAD_write_lock(lock))
		return 0;
	if (g())
		return 0;
	CRYPTO_THREAD_unlock(lock);
	return 1;
}`, "6:lock (CRYPTO_RWLOCK)"},
		{"pthread lock checked for failure", `int f(pthread_rwlock_t *lock)
{
	if (pthread_rwlock_rdlock(lock) != 0)
		return 0;
	return 1;
}`, "5:lock (pthread_rwlock)"},
		{"taken and released under the same flag", `void f(bool already_locked)
{
	if (!already_locked)
		LWLockAcquire(ProcArrayLock, LW_EXCLUSIVE);
	work();
	if (!already_locked)
		LWLockRelease(ProcArrayLock);
}`, ""},
		{"same call as the condition", `void f(void)
{
	if (IsInParallelMode())
		LWLockAcquire(&x->lock, LW_EXCLUSIVE);
	g();
	if (IsInParallelMode())
		LWLockRelease(&x->lock);
}`, ""},
		{"flag changed between", `void f(bool locked)
{
	if (!locked)
		spin_lock(&l);
	locked = true;
	if (!locked)
		spin_unlock(&l);
}`, "8:&l (spin)?"},
		{"falls off the end", `void f(void)
{
	rcu_read_lock();
	g();
}`, "5:rcu"},
		{"switch with break", `void f(int c)
{
	switch (c) {
	case 1:
		spin_lock(&l);
		break;
	default:
		break;
	}
	spin_unlock(&l);
}`, ""},
		{"lock buffer", `void f(Buffer buf)
{
	LockBuffer(buf, BUFFER_LOCK_SHARE);
	if (PageIsNew(page))
	{
		LockBuffer(buf, BUFFER_LOCK_UNLOCK);
		return;
	}
	LockBuffer(buf, BUFFER_LOCK_UNLOCK);
}`, ""},
		{"error report ends the path", `void f(void)
{
	LWLockAcquire(ProcArrayLock, LW_EXCLUSIVE);
	if (bad)
		elog(ERROR, "bad");
	LWLockRelease(ProcArrayLock);
}`, ""},
		{"guard is released at the end of the block", `int f(struct s *s)
{
	guard(mutex)(&s->m);
	if (x)
		return 1;
	return 0;
}`, ""},
		{"else of #ifdef is not read", `void f(void)
{
#ifdef CONFIG_X
	spin_lock_irq(&l);
#else
	spin_lock(&l);
#endif
	spin_unlock(&l);
}`, ""},
		{"lock taken in a loop and released after", `void f(void)
{
	while (!spin_trylock(&l))
		cpu_relax();
	g();
	spin_unlock(&l);
}`, ""},
	}
	for _, c := range cases {
		r := locksOf(c.src)
		if got := exitsString(r); got != c.exits {
			t.Errorf("%s: exits\n  got  %q\n  want %q", c.name, got, c.exits)
		}
	}
}

func TestLocksCallsAndUnheld(t *testing.T) {
	r := locksOf(`int tcp_sendmsg(struct sock *sk, struct msghdr *msg, size_t size)
{
	int ret;

	lock_sock(sk);
	ret = tcp_sendmsg_locked(sk, msg, size);
	release_sock(sk);

	return ret;
}`)
	if got := callHeld(r, "tcp_sendmsg_locked"); got != "sk (sock)" {
		t.Errorf("held at tcp_sendmsg_locked = %q", got)
	}
	if len(r.Exits) != 0 || len(r.Ops) != 2 {
		t.Errorf("exits %v ops %v", r.Exits, r.Ops)
	}

	r = locksOf(`void f(struct s *s)
{
	if (x)
		spin_lock(&s->lock);
	g(s);
	spin_unlock(&s->lock);
	h(s);
}`)
	if got := callHeld(r, "g"); got != "&s->lock (spin)?" {
		t.Errorf("held at g = %q", got)
	}
	if callHeld(r, "h") != "" {
		t.Errorf("h should be called with nothing held: %v", r.Calls)
	}
	if len(r.Unheld) != 1 || !r.Unheld[0].Maybe || r.Unheld[0].Line != 6 {
		t.Errorf("unheld = %+v", r.Unheld)
	}

	// 名前の形から推す（rtnl_lock / rtnl_unlock）。引数のロックの式の中の呼び出しは、取る前に評価する
	r = locksOf(`void f(void)
{
	rtnl_lock();
	LWLockAcquire(BufferDescriptorGetContentLock(buf), LW_SHARED);
	g();
	LWLockRelease(BufferDescriptorGetContentLock(buf));
	__rtnl_unlock();
}`)
	if got := callHeld(r, "g"); got != "BufferDescriptorGetContentLock(buf) (LWLock),rtnl" {
		t.Errorf("held at g = %q", got)
	}
	if got := callHeld(r, "BufferDescriptorGetContentLock"); got != "BufferDescriptorGetContentLock(buf) (LWLock),rtnl" && got != "rtnl" {
		t.Errorf("held at the lock expression = %q", got)
	}
	if !r.Ops[0].Guessed || r.Ops[1].Guessed {
		t.Errorf("guessed flags: %+v", r.Ops)
	}
	if len(r.Exits) != 0 {
		t.Errorf("exits %v", r.Exits)
	}
}

func TestTruthMeansNonzero(t *testing.T) {
	cases := []struct {
		cond string
		want bool
	}{
		{"!spin_trylock(&l)", false},
		{"spin_trylock(&l)", true},
		{"unlikely(!spin_trylock(&l))", false},
		{"(ret = mutex_lock_interruptible(&m)) != 0", true},
		{"mutex_lock_interruptible(&m) == 0", false},
		{"x && spin_trylock(&l)", true},
	}
	for _, c := range cases {
		a := strings.Index(c.cond, "spin_trylock")
		if a < 0 {
			a = strings.Index(c.cond, "mutex_lock_interruptible")
		}
		b := a + strings.Index(c.cond[a:], ")") + 1
		if got := truthMeansNonzero(c.cond, a, b); got != c.want {
			t.Errorf("%s: got %v", c.cond, got)
		}
	}
}
