/* 経路の途中に、別のファイルにも同じ名前の static がある */
void x(void);

static void helper(void)
{
}

void from(void)
{
    helper();
    x();
}

// want path from to = from>x>helper>to
// want path f1 f6 = f1>f2>f3>f4>f5>f6
