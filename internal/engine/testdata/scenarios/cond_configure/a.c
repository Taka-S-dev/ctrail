void check_all(void);

void run(void)
{
#ifdef USE_CHECKS
    check_all();
#endif
}

void run_fast(void)
{
#ifdef HAVE_FAST_PATH
    check_all();
#endif
}

void run_never(void)
{
#ifdef NEVER_SET_ANYWHERE
    check_all();
#endif
}

void check_all(void)
{
}

// want callers-likely check_all = run:-+configure run_fast:-+configure run_never:off
// want macro-profile -- BLOCK_BYTES = ?
