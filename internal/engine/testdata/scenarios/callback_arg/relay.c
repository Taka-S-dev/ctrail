typedef int (*access_fn)(void *);

static int scan_fetch(void *node, int mode, access_fn fetch)
{
    if (mode)
        return 0;
    return fetch(node);
}

static int scan_extended(void *node, access_fn fetch, int qual)
{
    if (qual)
        return scan_fetch(node, 1, fetch);
    return scan_fetch(node, 0, fetch);
}

static int seq_next(void *node)
{
    return node != 0;
}

int seq_scan(void *node)
{
    return scan_extended(node, seq_next, 0);
}

/* 2 行から同じ関数へ渡し直していても、引数を呼ぶ行は 1 つ */
// want callers-param seq_next = seq_scan>scan_fetch:7:scan_extended
