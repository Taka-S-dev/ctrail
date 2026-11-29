/* 使われていない static 関数を見つける */
static int helper(int x);

static int helper(int x)
{
    return x ? helper(x - 1) : 0; /* 自分を呼ぶだけでは使われていない */
}

static int used_by_table(int x) { return x; }
static int used_directly(int x) { return x; }

#if 0
static int only_in_if0(int x) { return x; }
int caller_in_if0(void) { return only_in_if0(1); }
#endif
static int called_only_in_if0(int x) { return x; }
#if 0
int dead(void) { return called_only_in_if0(1); }
#endif

struct ops { int (*f)(int); };
const struct ops tab = { used_by_table };

int api(void)
{
    return used_directly(1);
}

// want unused u.c = called_only_in_if0 helper
