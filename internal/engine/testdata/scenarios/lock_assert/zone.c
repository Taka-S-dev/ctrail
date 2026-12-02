/* 持っていると言い切る呼び出し（lockdep_assert_held、Assert(LWLockHeldByMe(l))、宣言の
   __must_hold）は、そこから先でロックを持っている証として読む。持っているかを調べるだけの
   if (LWLockHeldByMe(l)) は証にしない */
struct zone { int lock; int nr; };
typedef int LWLock;
extern LWLock *ProcArrayLock;

void spin_lock(int *l);
void spin_unlock(int *l);
void LWLockAcquire(LWLock *l, int mode);
void LWLockRelease(LWLock *l);
int LWLockHeldByMe(LWLock *l);
void lockdep_assert_held(int *l);
#define Assert(c) ((void) (c))
void update(struct zone *z);
void note(void);

void account(struct zone *z)
{
    lockdep_assert_held(&z->lock);
    update(z);
}

void caller_locked(struct zone *z)
{
    spin_lock(&z->lock);
    account(z);
    spin_unlock(&z->lock);
}

void caller_bare(struct zone *z)
{
    account(z);
}

/* 言い切ったロックを放すのは、取っていないロックを放すのではない */
void unlock_for_caller(struct zone *z)
{
    lockdep_assert_held(&z->lock);
    spin_unlock(&z->lock);
}

void end_xact(void)
{
    Assert(LWLockHeldByMe(ProcArrayLock));
    note();
}

void maybe_locked(void)
{
    if (LWLockHeldByMe(ProcArrayLock))
        return;
    note();
}

void must_hold(struct zone *z) __must_hold(&z->lock)
{
    update(z);
}

// want locks-calls account = 21:update:&z->lock(asserted)
// want locks-exits account =
// want locks-unheld unlock_for_caller =
// want locks-calls end_xact = 46:note:ProcArrayLock(LWLock,asserted)
// want locks-calls maybe_locked =
// want locks-calls must_hold = 58:update:&z->lock(asserted)
// want callers-held account = caller_locked:&z->lock(spin) caller_bare:-
// want callers-asserts account = &z->lock(asserted)at20

/* refs --held: 書き込みの行ごとに、その行で持っているロック */
void set_locked(struct zone *z)
{
    spin_lock(&z->lock);
    z->nr = 1;
    spin_unlock(&z->lock);
}

void set_asserted(struct zone *z)
{
    lockdep_assert_held(&z->lock);
    z->nr = 2;
}

void set_bare(struct zone *z)
{
    z->nr = 3;
}

// want refs-held nr = set_locked:&z->lock(spin) set_asserted:&z->lock(asserted) set_bare:-
