#include "node.h"

static int ExecNode04(PlanState *node)
{
    return node->kind + 4;
}

void InitNode04(PlanState *ps)
{
    ps->exec = ExecNode04;
}
