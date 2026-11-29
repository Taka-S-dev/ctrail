void foo(int x) { (void)x; }

#define CALL_FOO(x) foo(x)

void bar(void)
{
    CALL_FOO(1);
}

void baz(void)
{
    foo(2);
}

/* 継続行で書いたマクロ（呼び出しは2行目にある） */
#define CALL_FOO2(a, b) \
    do { \
        foo((a) + (b)); \
    } while (0)

/* マクロを呼ぶマクロ */
#define CALL_FOO3(x) CALL_FOO(x)

void qux(void)
{
    CALL_FOO2(1, 2);
}

void quux(void)
{
    CALL_FOO3(3);
}

// want callers foo = bar baz qux quux
// want callees bar = foo
// want callees baz = foo
// want callees qux = foo
