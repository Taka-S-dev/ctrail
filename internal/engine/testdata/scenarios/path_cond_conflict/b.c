void to(void)
{
}

void mid(void)
{
#ifndef FEATURE
    to();
#endif
}

void mid2(void)
{
#if defined(FEATURE) && !defined(OTHER)
    to();
#endif
}
