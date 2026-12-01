/* stack: フレームの組ごとに、呼び出しが見えるか */
static int helper(int x) { return x + 1; }

void leaf(int x) { (void)x; }

/* インライン化されてスタックから消えやすい static の関数 */
static void inl(int x) { leaf(x); }

#define CALL_LEAF(x) leaf(x)

struct ops { void (*run)(int); };
void (*hook_fn)(int);

void by_ptr(int x) { (void)x; }
void by_hook(int x) { (void)x; }
static struct ops my_ops = { .run = by_ptr };

void top(struct ops *o)
{
    helper(1);
    CALL_LEAF(3);
    o->run(4);
    hook_fn(5);
}

void mid(void)
{
    inl(2);
}

void via_local(void)
{
    void (*fp)(int) = by_ptr;
    fp(1);
}

void init(void) { hook_fn = by_hook; (void)my_ops; }
void lonely(void) { }

// want stack helper top = helper<top:direct
// want stack-def helper top = helper:a.c:2 top:a.c:18
// want stack leaf top = leaf<top:macro
// want stack leaf mid = leaf<mid:bridge
// want stack by_ptr top = by_ptr<top:pointer
// want stack by_hook top = by_hook<top:pointer
// want stack by_ptr via_local = by_ptr<via_local:local
// want stack lonely top = lonely<top:unseen
// want stack lonely printf top = lonely<printf:unknown printf<top:unseen
// want stack-order mid leaf = outermost-first
// want stack-order leaf mid = innermost-first
// want stack-def helper@b.c:3 = helper:b.c:2
// want stack-def helper@/build/x/b.c:3 other = helper:b.c:2 other:b.c:3
// want stack-line helper@a.c:2 top@a.c:28 = helper:ok top:other

/* context に名前をいくつも渡す: 名前の間の経路（逆向きも）と、それぞれの context */
// want context-links top by_ptr lonely = top>by_ptr by_ptr/lonely ctx:top ctx:by_ptr ctx:lonely
// want context-links leaf mid = leaf<mid ctx:leaf ctx:mid
