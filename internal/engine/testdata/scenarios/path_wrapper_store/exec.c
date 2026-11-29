/* 本物の関数を引数で受け取り、メンバーに入れるラッパー（postgres の ExecSetExecProcNode）。
   呼ぶ側は別のメンバー（ExecProcNode）に入れた最初の関数（ExecProcNodeFirst）を通して、
   ラッパーが入れたメンバー（ExecProcNodeReal）を呼ぶ */
typedef struct PlanState PlanState;
typedef int (*ExecProcNodeMtd)(PlanState *pstate);

struct PlanState {
    ExecProcNodeMtd ExecProcNode;
    ExecProcNodeMtd ExecProcNodeReal;
    int kind;
};

static int ExecProcNodeFirst(PlanState *node)
{
    return node->ExecProcNodeReal(node);
}

void ExecSetExecProcNode(PlanState *node, ExecProcNodeMtd function)
{
    node->ExecProcNodeReal = function;
    node->ExecProcNode = ExecProcNodeFirst;
}

static int ExecSeqScan(PlanState *pstate)
{
    return pstate->kind;
}

void ExecInitSeqScan(PlanState *ps)
{
    ExecSetExecProcNode(ps, ExecSeqScan);
}

static inline int ExecProcNode(PlanState *node)
{
    return node->ExecProcNode(node);
}

int ExecutePlan(PlanState *ps)
{
    return ExecProcNode(ps);
}

// want path ExecutePlan ExecSeqScan = ExecutePlan>ExecProcNode>ExecProcNodeFirst>ExecSeqScan
