void target(void);

void t_caller(void)
{
#ifndef CONFIG_X
    other();
#else
    target();
#endif
}
