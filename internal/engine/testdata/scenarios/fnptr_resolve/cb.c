/* 関数の戻り値を入れたローカルの関数ポインタ（openssl の state_machine の cb）。
   get_callback は値を返す関数で、cb に入る関数ではない */
typedef void (*info_cb) (int where, int ret);

struct ssl {
    info_cb info_callback;
};

static info_cb get_callback(struct ssl *s)
{
    return s->info_callback;
}

void work(void)
{
}

int state_machine(struct ssl *s, int server)
{
    void (*cb) (int where, int ret) = NULL;

    cb = get_callback(s);
    if (cb != NULL)
        cb(1, 0);
    work();
    if (server)
        cb(2, 1);
    else
        cb(3, 1);
    return 0;
}

// want callees state_machine = get_callback cb work
// want callee-lines state_machine = get_callback:22 cb:24 work:25 cb:27 cb:29
// want callee-from state_machine = cb:the_return_value_of_get_callback

/*
 * The context of a function { with braces in its comment }.
 */
static int
self_ctx(int x)
{
    work();
    return x;
}

// want context-callees self_ctx = work
