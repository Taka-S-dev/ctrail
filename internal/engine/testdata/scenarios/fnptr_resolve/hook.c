/* 関数の外の関数ポインタの変数（postgres の ExecutorRun_hook）。プラグインが入れ、
   本体は `(*hook)(...)` か `hook(...)` で呼ぶ */
typedef void (*run_hook_type) (int n);

run_hook_type run_hook = NULL;
run_hook_type prev_run_hook = NULL;

void standard_run(int n)
{
}

static void my_run(int n)
{
    standard_run(n);
}

void install_hook(void)
{
    prev_run_hook = run_hook;
    run_hook = my_run;
}

void exec_run(int n)
{
    if (run_hook)
        (*run_hook) (n);
    else
        standard_run(n);
}

void exec_run_plain(int n)
{
    if (run_hook)
        run_hook(n);
}

// want callees exec_run = standard_run
// want indirect exec_run = run_hook
// want indirect-to exec_run = run_hook>my_run
// want indirect-to exec_run_plain = run_hook>my_run
// want callers run_hook = exec_run exec_run_plain
// want targets-at hook.c:26 = my_run
// want targets run_hook = my_run
