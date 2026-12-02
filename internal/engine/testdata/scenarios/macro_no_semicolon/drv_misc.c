/* static と読めても、ほかのファイルのコードに名前が出るなら「たぶん使われている」 */
static int drv_helper(void)
{
    return 0;
}

static int drv_lonely(void)
{
    return 1;
}

// want unused drv_misc.c = drv_lonely
