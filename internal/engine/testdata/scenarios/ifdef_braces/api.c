int helper2(int a);

#ifdef NEW_API
int api(int a, int b)
#else
int api(int a)
#endif
{
    return helper2(a);
}

int helper2(int a)
{
    return a;
}

int user(void)
{
    return api(1);
}

// want callers helper2 = api
// want callees user = api
// want callers api = user
