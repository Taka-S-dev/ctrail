/* 同じ名前の static 関数が別のファイルにもある（Linux の probe のような形） */
static int helper(int x)
{
    return x + 1;
}

int fa(void)
{
    return helper(1);
}

// want callers fa = fc
// want callees fa = helper
// want path fc helper = fc>fa>helper
// want callers helper@a.c = fa
// want impact helper@a.c = fa fc
