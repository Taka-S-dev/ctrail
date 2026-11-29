/* ## で _handler とつなぐマクロがあっても、残りの部分（b）をマクロに渡す所が無ければ、
   b_handler は作られない。a はマクロに渡しているので、a_handler はたぶん使われている */
#define HANDLER(n) n##_handler

struct ops { int (*f)(void); };

static int a_handler(void)
{
    return 1;
}

static int b_handler(void)
{
    return 2;
}

const struct ops x_ops = { HANDLER(a) };

// want unused x.c = b_handler
