/* static と名前の間に属性・戻り値の型・コメントの行が何行も入った定義 */
static
__attribute__((noinline))
__attribute__((cold))
/* a の側だけで使う */
int
helper(void)
{
    return 0;
}

void use_a(void)
{
    helper();
}

// want callers helper@p/a.c = use_a
// want callers helper@q/b.c = use_b use_c
