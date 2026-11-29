#include "node.h"

static int ExecNode06(PlanState *node)
{
    return node->kind + 6;
}

void InitNode06(PlanState *ps)
{
    ps->exec = ExecNode06;
}
