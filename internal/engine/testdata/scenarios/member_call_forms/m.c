/* 表のメンバーを通す呼び出しの、受け手を読めない書き方 */
struct mops {
    int (*mread)(int);
};

static int m_read(int x) { return x; }

struct mops m_tab = { .mread = m_read };
struct mops m_arr[4];

int f_arr(int i)
{
    return m_arr[i].mread(1);
}

int f_old(struct mops *p)
{
    return (*p->mread)(3);
}

/* 括弧で囲んだメンバーを調べるだけの行は呼び出しではない */
int f_check(struct mops *p)
{
    if (p->mread) (void)0;
    return 0;
}

// want callers2 m_read = m_tab>f_arr m_tab>f_old
