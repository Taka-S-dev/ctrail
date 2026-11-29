/* 呼び出しでない使い方を「calls」と書かない */
int work(void) { return 1; }

static int (*hook)(void);

void setter(void) { hook = work; }
void *addr(void) { return (void *)&work; }
int caller(void) { return work(); }

struct ops { int (*build)(void); };

int leaf(void) { return 2; }
int impl_build(void) { return leaf(); }
static struct ops impl = { .build = impl_build };

int wrapper(struct ops *o) { return o->build(); }

// want impact-how work = setter:stores addr:takes-the-address-of caller:calls
// want impact-how leaf = impl_build:calls impl:table wrapper:calls-->build-of
// want impact-regs leaf =
