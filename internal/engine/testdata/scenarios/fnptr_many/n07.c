#include "node.h"

static int ExecNode07(PlanState *node)
{
    return node->kind + 7;
}

void InitNode07(PlanState *ps)
{
    ps->exec = ExecNode07;
}
