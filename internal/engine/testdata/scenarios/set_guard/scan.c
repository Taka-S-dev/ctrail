/* どの関数を入れるかを条件で選ぶ（postgres の nodeSeqscan.c の ExecProcNode）。
   行き先ごとに、入れている行の条件が読めないと、どれがいつ使われるか分からない */
struct planstate {
    int (*exec)(struct planstate *ps);
    void *qual;
    void *proj;
};

typedef int (*hook_type)(int n);

hook_type start_hook = 0;

static int scan_plain(struct planstate *ps) { return 0; }
static int scan_qual(struct planstate *ps) { return 1; }
static int scan_proj(struct planstate *ps) { return 2; }
static int scan_epq(struct planstate *ps) { return 3; }
static int my_start(int n) { return n; }

void init_scan(struct planstate *ps, int epq)
{
    if (epq)
        ps->exec = scan_epq;
    else if (ps->qual == 0)
    {
        if (ps->proj == 0)
            ps->exec = scan_plain;
        else
            ps->exec = scan_proj;
    }
    else
        ps->exec = scan_qual;
}

void install(void)
{
#ifdef USE_START_HOOK
    start_hook = my_start;
#endif
}

// want targets-when exec planstate = scan_epq:if_epq scan_plain:else_of_epq;if_ps->qual_==_0;if_ps->proj_==_0 scan_proj:else_of_epq;if_ps->qual_==_0;else_of_ps->proj_==_0 scan_qual:else_of_epq;else_of_ps->qual_==_0
// want targets-when start_hook = my_start:#USE_START_HOOK
