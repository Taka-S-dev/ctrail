/* 行き先が多い関数ポインタを、ヘッダーの static inline から呼ぶ（postgres の ExecProcNode の形） */
typedef struct PlanState PlanState;
struct PlanState {
    int kind;
    int (*exec)(PlanState *node);
};

static inline int ExecProcNode(PlanState *node)
{
    return node->exec(node);
}
