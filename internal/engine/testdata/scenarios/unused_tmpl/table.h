/* 型紙のヘッダー。取り込む側が PREFIX を決め、名前は PREFIX_allocate になる
   （Concat → MAKE_NAME_ → MAKE_NAME → ALLOCATE の 3 段） */
#define Concat(x, y) x##y
#define MAKE_PREFIX(a) Concat(a, _)
#define MAKE_NAME_(a, b) Concat(a, b)
#define MAKE_NAME(name) MAKE_NAME_(MAKE_PREFIX(PREFIX), name)
#define ALLOCATE MAKE_NAME(allocate)
#define RELEASE MAKE_NAME(release)

static void *grow(int n)
{
	return ALLOCATE(n);
}
