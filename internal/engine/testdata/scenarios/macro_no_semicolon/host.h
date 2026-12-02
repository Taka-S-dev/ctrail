struct cmd;
struct host;

struct host_ops {
    int (*queuecommand)(struct host *, struct cmd *);
};

#define DEF_QCMD(func_name)                                      \
int func_name(struct host *shost, struct cmd *cmd)               \
{                                                                \
    return func_name##_lck(cmd);                                 \
}

void drv_online_wait(int n);
