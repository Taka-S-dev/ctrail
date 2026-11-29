#include "node.h"

static int ExecNode01(PlanState *node)
{
    return node->kind + 1;
}

void InitNode01(PlanState *ps)
{
    ps->exec = ExecNode01;
}
