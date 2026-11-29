/* Linux の lib/ と tools/lib/ のように、同じ名前のファイルが別の場所にある */
static int helper(void)
{
    return 1;
}

int lib_a(void)
{
    return helper();
}

// Unlike the static helper elsewhere, this one is exported
int exported(void)
{
    return 2;
}

// want callers helper@lib/r.c = lib_a
// want callers helper@tools/lib/r.c = tools_a
// want unused lib =
