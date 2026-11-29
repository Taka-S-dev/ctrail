#include "inl.h"

void h(void) { }

void g(void)
{
#ifdef CONFIG_X
    h();
#endif
}

void k(void)
{
#if 0
    h();
#endif
}

void m(void)
{
#ifndef USE_FAST
    h();
#else
    fast_path();
#endif
}

void n(void)
{
#if defined(HAVE_ZLIB) && !defined(NO_DEFLATE)
    h();
#endif
}

// want callers h = g m n inl_wrap
// want callers-cond h = g:CONFIG_X* m:!USE_FAST n:defined(HAVE_ZLIB)&&!defined(NO_DEFLATE)* inl_wrap
