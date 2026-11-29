#include "list.h"

STACK_OF(item) *find_one(void)
{
    return 0;
}

static STACK_OF(item)
*pick(int n)
{
    (void)n;
    return find_one();
}

int use_a(void)
{
    return pick(1) != 0;
}

// want def find_one = a.c
// want def pick@a.c = a.c
// want callers find_one = pick
// want callers pick@a.c = use_a
// want callees use_a = pick
