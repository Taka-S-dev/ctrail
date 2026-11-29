/* その行で見えている名前: return の後ろは宣言ではない。後ろの宣言と閉じた塊の宣言は見えない。宣言の行そのものでは、その宣言が見えている */
static int g_val;
static int count;

int f(void)
{
    return g_val;
}

void g(void)
{
    count++;
    {
        int count = 0;
        count++;
    }
    count--;
}

// want def-at g_val s.c:7 = var@s.c:2
// want def-at count s.c:12 = var@s.c:3
// want def-at count s.c:15 = local@s.c:14
// want def-at count s.c:17 = var@s.c:3

int h(int n)
{
    int count = n;
    return count;
}

// want def-at count s.c:27 = local@s.c:27
// want def-at count s.c:28 = local@s.c:27
