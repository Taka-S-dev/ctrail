/* stack: 2 段のマクロ（#if で 2 つの #define）を通した報告の関数と、インライン化された関数の
   メンバー呼び出し */
void errfinish(const char *f, int l);
int errstart(int lv);
void errmsg(const char *m);

#ifdef HAVE_CONSTANT_P
#define report_domain(lv, dom, ...) \
	do { \
		if (errstart(lv)) \
			__VA_ARGS__, errfinish(__FILE__, __LINE__); \
	} while (0)
#else
#define report_domain(lv, dom, ...) \
	do { \
		const int lv_ = (lv); \
		if (errstart(lv_)) \
			__VA_ARGS__, errfinish(__FILE__, __LINE__); \
	} while (0)
#endif

#define report(lv, ...) report_domain(lv, 0, __VA_ARGS__)

void errfinish(const char *f, int l) { (void)f; (void)l; }
int errstart(int lv) { return lv; }
void errmsg(const char *m) { (void)m; }

int readblocks(int n)
{
    if (n < 0)
        report(20,
               errmsg("negative"));
    return n;
}

struct tableam { void (*copy_data)(int); };
struct rel { const struct tableam *am; };

static void heap_copy_data(int x) { readblocks(x); }

static const struct tableam heap_methods = {
    .copy_data = heap_copy_data,
};

static inline void table_copy_data(struct rel *r, int x)
{
    r->am->copy_data(x);
}

void set_tablespace(struct rel *r)
{
    table_copy_data(r, 1);
    (void)heap_methods;
}

// want stack errfinish@err.c:24 readblocks@err.c:32 = errfinish<readblocks:macro
// want stack-next errfinish@err.c:24 readblocks@err.c:32 set_tablespace@err.c:50 = readblocks
// want stack heap_copy_data set_tablespace = heap_copy_data<set_tablespace:bridge
