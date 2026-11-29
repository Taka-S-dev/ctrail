#include "inc/m.h"

#define LOCAL_LIMIT (ANSWER + 1)

int f(void)
{
	int n = LOCAL_LIMIT;
	return n;
}

// want expand WRAP(run) = do_run("run")
// want expand LOG("x") LOG("y", 1, 2) = log_at(__LINE__, "x") log_at(__LINE__, "y",1, 2)
// want expand-at a.c:7 = int n = (42 + 1);
// want expand-alts GET(p) = GET:inc/m.h:6
// want expand GET(p) = slow_get(p)
