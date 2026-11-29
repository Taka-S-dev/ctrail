/* 自分を呼ぶ関数、互いに呼び合う関数、呼ばない関数 */
#include "a.h"

// want path fact fact = fact>fact
// want path even even = even>odd>even
// want path leaf leaf = none
// want path walk walk = none
// want cycles . = fact even+odd helper@other.c
// want cycles rec.c = fact even+odd
int fact(int n)
{
    if (n <= 1)
        return 1;
    return n * fact(n - 1);
}

static int odd(int n);

static int even(int n)
{
    return n == 0 ? 1 : odd(n - 1);
}

static int odd(int n)
{
    return n == 0 ? 0 : even(n - 1);
}

/* 見出しと { が同じ行でも、見出しの leaf( は呼び出しではない */
int leaf(int x) {
    return x + 1;
}

static int helper(int n)
{
    return n;
}

int walk(int n)
{
    return leaf(n) + fact(n) + even(n) + helper(n);
}
