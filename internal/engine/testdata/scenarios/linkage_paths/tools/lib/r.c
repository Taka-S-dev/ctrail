static int helper(void)
{
    return 3;
}

int exported(void);

int tools_a(void)
{
    return helper() + exported();
}
