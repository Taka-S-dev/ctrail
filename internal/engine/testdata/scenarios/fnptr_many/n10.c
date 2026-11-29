#include "node.h"

static int ExecNode10(PlanState *node)
{
    return node->kind + 10;
}

void InitNode10(PlanState *ps)
{
    ps->exec = ExecNode10;
}
