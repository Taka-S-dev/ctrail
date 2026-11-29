#include "mid.h"

int use_deep(void)
{
    return helper();
}

// want callee-conf use_deep = helper:high
