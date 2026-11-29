/* 関数の外の関数ポインタの変数（postgres の ExecutorRun_hook、planner_hook）。
   本体が通して呼び、拡張が前の値を取っておいてから自分の関数を入れる */
#include "exec.h"

ExecutorRun_hook_type ExecutorRun_hook = NULL;
planner_hook_type planner_hook = NULL;
static void (*cancel_callback) (void) = NULL;
void (*shmem_hook) (int size);
unused_hook_type unused_hook = NULL;

struct node {
    planner_hook_type planner_hook;
};

void standard_ExecutorRun(int n)
{
}

void ExecutorRun(int n)
{
    if (ExecutorRun_hook)
        (*ExecutorRun_hook) (n);
    else
        standard_ExecutorRun(n);
}

int planner(int q)
{
    if (planner_hook)
        return planner_hook(q);
    return 0;
}

void set_cancel(void (*cb) (void))
{
    cancel_callback = cb;
}

void do_cancel(void)
{
    if (cancel_callback != NULL)
        cancel_callback();
}

int member_only(struct node *n)
{
    return n->planner_hook(1);
}

static int (* const init_hook) (int q) = planner;

int use_init(void)
{
    return init_hook(1);
}

int shadowed(int q)
{
    planner_hook_type planner_hook = 0;
    return planner_hook(q);
}

// want hooks . = ExecutorRun_hook:c=1:s=1:v=1:u=1 planner_hook:c=1:s=1:v=1:u=1 cancel_callback:c=1:s=1:v=0:u=1 shmem_hook:c=0:s=1:v=0:u=0 prev_ExecutorRun:c=1:s=1:v=0:u=1 prev_planner:c=1:s=1:v=0:u=0 init_hook:c=1:s=1:v=0:u=0
// want hooks-unused . = unused_hook
// want hooks-sets . = ExecutorRun_hook=my_ExecutorRun:if_!loaded ExecutorRun_hook>prev_ExecutorRun planner_hook=my_planner: planner_hook>prev_planner cancel_callback=cb: shmem_hook=my_shmem:#USE_SHMEM prev_ExecutorRun=ExecutorRun_hook: prev_planner=planner_hook: init_hook=planner:
// want hooks-decls . = ExecutorRun_hook:exec.h:9 planner_hook:exec.h:10 shmem_hook:exec.h:11
