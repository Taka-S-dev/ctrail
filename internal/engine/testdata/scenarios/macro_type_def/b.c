#include "list.h"

static STACK_OF(item)
*pick(int n)
{
    (void)n;
    return 0;
}

int use_b(void)
{
    return pick(2) != 0;
}

// want callers pick@b.c = use_b
// want path use_b pick@b.c = use_b>pick
