#include "../lib/unrelated.h"

int use_inc(void)
{
    return helper();
}

// want callee-conf use_inc = helper:high
