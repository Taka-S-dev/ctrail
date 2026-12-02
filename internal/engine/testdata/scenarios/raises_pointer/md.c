/* raises: 関数ポインタの表を通した呼び出しの先のエラーと、default の「知らない値」を後に */
struct smgr { int (*readv)(int); };

int md_readv(int b)
{
    if (b < 0)
        ereport(ERROR, (errmsg("could not read blocks %d", b)));
    return b;
}

static const struct smgr smgrsw[] = {
    { .readv = md_readv },
};

int smgrreadv(int b)
{
    return smgrsw[0].readv(b);
}

int read_buffer(int b)
{
    return smgrreadv(b);
}

int lock_mode(int m)
{
    switch (m)
    {
        case 1:
            return 1;
        default:
            elog(ERROR, "unrecognized lock mode: %d", m);
    }
    return 0;
}

int entry(int b)
{
    lock_mode(b);
    return read_buffer(b);
}

// want raises entry 3 = ERROR:entry>lock_mode ERROR:entry>read_buffer>smgrreadv>md_readv
// want raises-first entry 3 = md_readv
