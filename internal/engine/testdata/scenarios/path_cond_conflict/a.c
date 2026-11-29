/* 経路の 2 つの呼び出しが、同じマクロの #ifdef と #ifndef の中にある */
void mid(void);
void mid2(void);

void from(void)
{
#ifdef FEATURE
    mid();
#endif
}

void from2(void)
{
#ifdef FEATURE
    mid2();
#endif
}

// want path from to = from>mid>to
// want path-conf from to = low
// want path from2 to = from2>mid2>to
// want path-conf from2 to = high
