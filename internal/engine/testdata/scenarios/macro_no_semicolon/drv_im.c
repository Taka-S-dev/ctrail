#include "host.h"

static int drv_queuecommand_lck(struct cmd *cmd)
{
    return cmd != 0;
}

static DEF_QCMD(drv_queuecommand)

void
drv_online_wait(int n)
{
    while (n > 0)
        n--;
}

/* 型の行が 1 行目と同じ行の形も */
static DEF_QCMD(drv_queuecommand2)

int drv_other(int n)
{
    return n + 1;
}

static int drv_queuecommand2_lck(struct cmd *cmd)
{
    return cmd == 0;
}

struct host_ops drv_ops = {
    .queuecommand = drv_queuecommand,
};

/* マクロが作る関数は、そのマクロの呼び出しの行を定義として示す */
// want def drv_online_wait = drv_im.c
// want def drv_other = drv_im.c
// want def-kind drv_queuecommand = macro_use@drv_im.c:8
// want targets-def queuecommand host_ops = drv_queuecommand@drv_im.c
/* 前の行の static はマクロの呼び出しのもの。drv_online_wait は static ではなく、ほかのファイルから呼ばれる */
// want unused drv_im.c =
/* 名前で呼んでいる所が無く、マクロが ## で名前を作って呼ぶ */
// want callers-kind drv_queuecommand_lck = -:pasted
