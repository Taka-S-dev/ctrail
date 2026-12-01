void ext9_dax_read(void);

void ext9_read(void)
{
#ifdef CONFIG_FS_DAX
    ext9_dax_read();
#endif
}

void ext9_read2(void)
{
#ifdef CONFIG_EXT9_FS
    ext9_dax_read();
#endif
}

void ext9_read3(void)
{
#ifdef NOT_A_CONFIG_NAME
    ext9_dax_read();
#endif
}

void ext9_dax_read(void)
{
}

// fs/Kconfig is sourced but absent, so CONFIG_FS_DAX may be defined there: no "likely" guess.
// want callers-likely ext9_dax_read = ext9_read:-+gap ext9_read2:- ext9_read3:off
