/* stack: 本体の呼び出しの名前では見えない段（名前で渡す、登録、間の関数が消えた段） */
#define INDIRECT_CALL_2(f, f2, f1, ...) ((f) == f2 ? f2(__VA_ARGS__) : (f) == f1 ? f1(__VA_ARGS__) : f(__VA_ARGS__))

struct proto { int (*handler)(int); };
struct dst { int (*input)(int); };
struct action { void (*action)(void); };

int tcp_rcv(int x) { return x; }
int udp_rcv(int x) { return x; }

/* マクロに名前で渡す */
int deliver(struct proto *p, int x)
{
    return INDIRECT_CALL_2(p->handler, tcp_rcv, udp_rcv, x);
}

/* 受けた引数を呼ぶ関数に、名前で渡す */
static inline int run_hook(int x, int (*okfn)(int))
{
    return okfn(x);
}

static int local_finish(int x) { return deliver(0, x); }

int local_in(int x)
{
    return run_hook(x,
                    local_finish);
}

/* 名前で渡した関数の中の、インライン化される関数が名前で渡す（2 段の間の関数） */
static inline int dst_in(struct dst *d, int x)
{
    return INDIRECT_CALL_2(d->input, local_in, udp_rcv, x);
}

static int rcv_finish(int x) { return dst_in(0, x); }

int ip_in(int x)
{
    return run_hook(x, rcv_finish);
}

/* 引数で受けた関数を表のメンバーへ入れる登録 */
static struct action vec[4];

void open_action(int nr, void (*action)(void))
{
    vec[nr].action = action;
}

void rx_action(void) { ip_in(1); }

void dev_init(void) { open_action(1, rx_action); }

void run_actions(void)
{
    struct action *h = vec;
    h->action();
}

// want stack tcp_rcv deliver = tcp_rcv<deliver:passed
// want stack local_finish local_in = local_finish<local_in:passed
// want stack local_in ip_in = local_in<ip_in:bridge
// want stack rx_action run_actions = rx_action<run_actions:pointer
