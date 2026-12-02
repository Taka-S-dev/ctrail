/* stack: 実行時の登録（マクロで入れるワーク、別の関数へ渡してから入れるスレッド）で
 * 関数ポインタに入り、呼び出し元は写したポインタを通して呼ぶ段 */
struct work { void (*func)(struct work *); };
struct worker { void (*current_func)(struct work *); };
struct create_info { int (*threadfn)(void *); };

#define __INIT_WORK_KEY(_work, _func, _key) \
	do { (_work)->func = (_func); } while (0)
#define __INIT_WORK(_work, _func) __INIT_WORK_KEY((_work), (_func), 0)
#define INIT_WORK(_work, _func) __INIT_WORK((_work), (_func))

static struct work run_work;
static struct create_info info;

static void run_work_fn(struct work *w) { (void)w; }

void setup(void) { INIT_WORK(&run_work, run_work_fn); }

static void process_one(struct worker *worker, struct work *work)
{
	worker->current_func = work->func;
	worker->current_func(work);
}

static __attribute__((unused)) int
__create_thread(int (*threadfn)(void *), void *data)
{
	info.threadfn = threadfn;
	return 0;
}

int create_thread(int (*threadfn)(void *), void *data)
{
	return __create_thread(threadfn, data);
}

static int worker_loop(void *arg) { process_one(arg, &run_work); return 0; }

void start(void) { create_thread(worker_loop, 0); }

static int kthread_main(void *arg)
{
	int (*threadfn)(void *) = info.threadfn;
	return threadfn(arg);
}

// want stack run_work_fn process_one = run_work_fn<process_one:pointer
// want stack worker_loop kthread_main = worker_loop<kthread_main:pointer
