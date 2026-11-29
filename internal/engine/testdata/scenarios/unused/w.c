#include "w.h"

static int proto_only(void)
{
    return 1;
}

/* #ifdef / #else で同じ名前の定義が 2 つ。どちらも使われていない */
#ifdef CONFIG_X
static int dupf(void)
{
    return 1;
}
#else
static int dupf(void)
{
    return 2;
}
#endif

/* 文字列の中だけに名前がある（alias）。確かな「未使用」ではない */
static int aliased(void)
{
    return 3;
}
int public_name(void) __attribute__((alias("aliased")));

// want unused w.c = dupf proto_only
