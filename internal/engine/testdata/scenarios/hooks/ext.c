/* 拡張: 前の値を取っておき、自分の関数を入れ、自分の中から前の値を呼ぶ */
#include "exec.h"

static ExecutorRun_hook_type prev_ExecutorRun = NULL;
static planner_hook_type prev_planner = NULL;
static int loaded;

static void my_ExecutorRun(int n)
{
    if (prev_ExecutorRun)
        prev_ExecutorRun(n);
}

static int my_planner(int q)
{
    return prev_planner ? prev_planner(q) : 0;
}

static void my_shmem(int size)
{
}

void _PG_init(void)
{
    prev_ExecutorRun = ExecutorRun_hook;
    if (!loaded)
        ExecutorRun_hook = my_ExecutorRun;
    prev_planner = planner_hook; planner_hook = my_planner;
#ifdef USE_SHMEM
    shmem_hook = my_shmem;
#endif
}
// want targets-def ExecutorRun_hook = my_ExecutorRun@ext.c
