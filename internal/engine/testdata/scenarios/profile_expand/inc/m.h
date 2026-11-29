#ifndef M_H
#define M_H

#ifdef USE_FAST
#define GET(p) fast_get(p)
#elif defined(USE_TRACE)
#define GET(p) traced_get(p)
#else
#define GET(p) slow_get(p)
#endif

#endif
