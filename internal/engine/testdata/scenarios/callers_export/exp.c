#define EXPORT_SYMBOL(sym) extern int __ksym_##sym
#define EXPORT_SYMBOL_GPL(sym) extern int __ksym_gpl_##sym
#define EXPORT_IPV6_MOD(sym) EXPORT_SYMBOL(sym)
#define EXPORT_TRACEPOINT_SYMBOL(name) extern int __tracepoint_##name

struct ops {
    int (*read)(int);
};

int file_read(int n)
{
    return n + 1;
}
EXPORT_SYMBOL_GPL(file_read);

int conn_request(int n)
{
    return file_read(n);
}
EXPORT_IPV6_MOD(conn_request);

static int other_read(int n) { return n; }

/* 本物の登録は残す */
static const struct ops my_ops = {
    .read = other_read,
};
EXPORT_SYMBOL(my_ops);

/* 書き出しは呼び出しでも登録でもない */
// want callers-kind file_read 2 = conn_request:call
// want impact-regs file_read =
// want callers-kind other_read = my_ops:table

/* トレースポイントの書き出しは、同じ名前の関数の書き出しではない */
static inline int kmal(int n) { return n; }
EXPORT_TRACEPOINT_SYMBOL(kmal);
int use_kmal(void) { return kmal(1); }

// want callers-exported file_read = EXPORT_SYMBOL_GPL
// want callers-exported kmal =
// want callers-kind kmal = use_kmal:call
// want sig-stores file_read =
// want sig-stores kmal =
