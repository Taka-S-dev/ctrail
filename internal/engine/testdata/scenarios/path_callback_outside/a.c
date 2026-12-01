/* ツリーの外の関数（定義が無い get_tree_bdev）に、ツリーの中の関数 fill_super を渡している。
   外の関数がそれを呼び返す段として辿る（確かさは low）。Linux の
   ext4_get_tree -> get_tree_bdev(fc, ext4_fill_super) -> ... -> ext4_mb_init */
int get_tree_bdev(void *fc, int (*fill)(void *sb));

static int mb_init(void *sb)
{
    (void)sb;
    return 0;
}

static int fill_super_impl(void *sb)
{
    return mb_init(sb);
}

static int fill_super(void *sb)
{
    return fill_super_impl(sb);
}

int get_tree(void *fc)
{
    return get_tree_bdev(fc, fill_super);
}

// want path get_tree mb_init = get_tree>fill_super>fill_super_impl>mb_init
// want path-conf get_tree mb_init = low
