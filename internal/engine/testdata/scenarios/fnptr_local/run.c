int f(int x) { return x; }
int g(int x) { return -x; }

int run(int c)
{
    int (*fp)(int) = f;
    if (c)
        fp = g;
    return fp(c);
}

// want callees run = f g
// want callers g = run

int f2(int x) { return x; }

int shadow(int (*f2)(int), int v)
{
    int g = v;
    return f2(g);
}

// want def-at f2 run.c:20 = param@run.c:17
// want def-at g run.c:20 = local@run.c:19
// want def-at f run.c:20 = func@run.c:1
// want callees shadow = f2
