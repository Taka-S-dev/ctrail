/* 8 段の経路（7 段の直接の呼び出しと、最後に関数ポインタ）。探索が軽ければ --depth の
   上限より深くても見つける（postgres の exec_simple_query から ExecSeqScan まで） */
struct node {
    int (*exec)(struct node *n);
};

static int scan(struct node *n)
{
    (void)n;
    return 0;
}

void init_scan(struct node *n)
{
    n->exec = scan;
}

int d7(struct node *n)
{
    return n->exec(n);
}

int d6(struct node *n) { return d7(n); }
int d5(struct node *n) { return d6(n); }
int d4(struct node *n) { return d5(n); }
int d3(struct node *n) { return d4(n); }
int d2(struct node *n) { return d3(n); }
int d1(struct node *n) { return d2(n); }
int d0(struct node *n) { return d1(n); }

// want path d0 scan = d0>d1>d2>d3>d4>d5>d6>d7>scan
// want path d0 d7 = d0>d1>d2>d3>d4>d5>d6>d7
