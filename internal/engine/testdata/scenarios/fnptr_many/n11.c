#include "node.h"

static int ExecNode11(PlanState *node)
{
    return node->kind + 11;
}

void InitNode11(PlanState *ps)
{
    ps->exec = ExecNode11;
}
