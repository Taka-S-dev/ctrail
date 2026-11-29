#include "io.h"
#undef putchar

int
putchar(int c)
{
    return putc(c, 0);
}

DEFINE_ONCE(init_once)
{
    return putchar('x');
}

int user(void)
{
    return init_once();
}

// want def putchar = putchar.c
// want callers putc = DEFINE_ONCE putchar
// want callers putchar = DEFINE_ONCE
