/* 別のファイルの同じ名前の static は、こちらの中だけで再帰する */
#include "a.h"
#include "c.h"

// want hubs-callers . 4 = even:2 leaf:2 fact:1 helper@other.c:1
static int helper(int n)
{
    return n ? helper(n - 1) : leaf(n);
}

int other(int n)
{
    return helper(n) + walk(n);
}
