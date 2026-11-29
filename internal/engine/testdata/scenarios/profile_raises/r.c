#include <stdlib.h>

static void f(int x)
{
#ifdef USE_ASSERT
	if (x < 0)
		abort();
#endif
	if (x > 10)
		abort();
}

// want raises-profile f -UUSE_ASSERT = abort:7:no abort:10:-
// want raises-profile f -DUSE_ASSERT = abort:7:yes abort:10:-
