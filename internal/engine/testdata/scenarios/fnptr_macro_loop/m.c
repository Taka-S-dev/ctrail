/* macros that call themselves must not be expanded without end */
typedef int (*FN)(int);
struct row { FN run; int n; };
int f1(int x) { return x; }
int f2(int x) { return x + 1; }
#define SELF(x) { SELF(x) }
#define WIDE(x) { WIDE(x), WIDE(x), WIDE(x), WIDE(x), WIDE(x), WIDE(x), WIDE(x), WIDE(x) }
#define PING(x) { PONG(x) }
#define PONG(x) { PING(x) }
#define OK(x) { x, 1 }
FN loop_tbl[] = { f1, SELF(f2), WIDE(f2), PING(f2) };
struct row rows[] = { OK(f2), SELF(f1), WIDE(f1) };
#define R4(x) x, x, x, x
#define R64(x) R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x), R4(x)
#define ROWS(x) R64({ WIDE(x), 1 })
struct row many[] = { { f1, 1 }, ROWS(f2), ROWS(f2), ROWS(f2), ROWS(f2), ROWS(f2), ROWS(f2), ROWS(f2), ROWS(f2) };
int by_many(int i) { return many[i].run(1); }
int by_loop(int i) { return loop_tbl[i](1); }
int by_rows(int i) { return rows[i].run(1); }

// want path by_loop f1 = by_loop>f1
// want path by_rows f2 = by_rows>f2
// want indirect by_loop = loop_tbl
// want path by_many f1 = by_many>f1
