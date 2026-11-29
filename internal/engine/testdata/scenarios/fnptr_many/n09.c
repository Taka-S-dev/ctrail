#include "node.h"

static int ExecNode09(PlanState *node)
{
    return node->kind + 9;
}

void InitNode09(PlanState *ps)
{
    ps->exec = ExecNode09;
}
