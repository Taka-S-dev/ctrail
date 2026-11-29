/* 関数の中のポインタとコールバックの書き方 */
#define __printf(a, b) __attribute__((format(printf, a, b)))

typedef void (*handler_t)(int);

int newh(int x) { return x; }
int oldh(int x) { return -x; }

int run(int c)
{
    int (*fp)(int) = newh;
    /* fp = oldh; was the handler before */
    return fp(c);
}

// want callees run = newh

static __printf(1, 2) void fire2(int n, handler_t cb2)
{
    cb2(n);
}

void on_other(int n) { (void)n; }

int main(void)
{
    fire2(1, on_other);
    return run(0);
}

// want callers2 on_other = main>fire2

/* キャストを付けて渡す、引数が次の行に続く呼び出しで渡す */
void fire3(int n, handler_t cb3)
{
    cb3(n);
}

void on_cast(int n) { (void)n; }
void on_split(int n) { (void)n; }

void setup(void)
{
    fire3(1, (handler_t)on_cast);
    fire3(2,
          on_split);
}

// want callers2 on_cast = setup>fire3
// want callers2 on_split = setup>fire3
