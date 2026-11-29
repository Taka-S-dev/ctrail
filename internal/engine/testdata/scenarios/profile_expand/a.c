#include "inc/m.h"

int run(void *p)
{
    return GET(p);
}

// want expand-profile -DUSE_FAST -- GET(p) = fast_get(p)
// want expand-profile -UUSE_FAST -DUSE_TRACE -- GET(p) = traced_get(p)
// want expand-profile -UUSE_FAST -UUSE_TRACE -- GET(p) = slow_get(p)
// want expand-profile -UUSE_FAST -- GET(p) = traced_get(p)
