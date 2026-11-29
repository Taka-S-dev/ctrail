/* a.c と同じフォルダにあるが、a.c の static には届かない */
int helper(void);

void use_c(void)
{
    helper();
}
