#include "node.h"

static int ExecNode03(PlanState *node)
{
    return node->kind + 3;
}

void InitNode03(PlanState *ps)
{
    ps->exec = ExecNode03;
}
