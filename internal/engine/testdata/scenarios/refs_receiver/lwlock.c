/* 同じ型の別の変数を通した使用（postgres の MyProc->lwWaiting と waiter->lwWaiting）。
   型で絞ると両方が残るので、受け手の式で絞る */
struct proc {
    int lwWaiting;
    struct proc *next;
};

struct proc *MyProc;
struct proc procs[4];

void lock_wait(void)
{
    MyProc->lwWaiting = 1;
}

void lock_wake(struct proc *waiter)
{
    waiter->lwWaiting = 0;
}

void lock_wake_next(void)
{
    MyProc->next->lwWaiting = 0;
}

void lock_clear(int i)
{
    procs[i].lwWaiting = 0;
    (*MyProc).lwWaiting = 0;
}

int lock_check(struct proc *waiter)
{
    return MyProc->lwWaiting + waiter->lwWaiting;
}

int lock_check_other(struct proc *waiter)
{
    return waiter->lwWaiting;
}

// want refs-recv lwWaiting MyProc = lock_wait lock_clear lock_check
// want refs-recv lwWaiting MyProc read = lock_check
// want refs-recv lwWaiting MyProc* = lock_wait lock_wake_next lock_clear lock_check
// want refs-recv lwWaiting MyProc->next = lock_wake_next
// want refs-recv lwWaiting procs[i] = lock_clear
// want refs-recv lwWaiting waiter = lock_wake lock_check lock_check_other
