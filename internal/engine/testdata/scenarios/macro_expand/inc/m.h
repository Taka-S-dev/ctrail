#define CAT(a, b) a ## b
#define STR(x) #x
#ifdef USE_FAST
#define GET(p) fast_get(p)
#else
#define GET(p) slow_get(p)
#endif
#define WRAP(x) CAT(do_, x)(STR(x))
#define LIST(h) for (h = first; h; h = h->next)
#define LOG(fmt, ...) log_at(__LINE__, fmt, ##__VA_ARGS__)
#define ANSWER 42
