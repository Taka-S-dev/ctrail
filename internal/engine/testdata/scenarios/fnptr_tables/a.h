typedef int (*PARSE_FN)(const char *);
typedef struct tagOPS { int kind; PARSE_FN parse; } OPS;
/* the same member name in another type: the receiver's type has to decide */
struct other { PARSE_FN parse; int n; };
typedef struct tagCTX { OPS *ops; PARSE_FN tbl[4]; struct other o; } CTX;
int p1(const char *);
int p2(const char *);
int p3(const char *);
int p4(const char *);
extern const OPS g_ops[];
extern PARSE_FN g_tbl[];
#define ENTRY(k, f) { k, f }
#define NAMED(k, f) { .kind = k, .parse = f }
