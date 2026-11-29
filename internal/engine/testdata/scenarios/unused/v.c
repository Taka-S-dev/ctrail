/* 引数が次の行に続くプロトタイプは、使っている内に入らない */
static int multi(int a,
                 int b);

static int multi(int a, int b)
{
    return a + b;
}

/* ## で短い断片とつないで名前を作るマクロ。op_add と hello_fn は使われている */
#define OP(n) op_##n
#define FN(x) x##_fn

static int op_add(void)
{
    return 1;
}

static int hello_fn(void)
{
    return 2;
}

int use_v(void)
{
    return OP(add)() + FN(hello)();
}

// want unused v.c = multi
