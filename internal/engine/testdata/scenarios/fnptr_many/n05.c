#include "node.h"

static int ExecNode05(PlanState *node)
{
    return node->kind + 5;
}

void InitNode05(PlanState *ps)
{
    ps->exec = ExecNode05;
}
