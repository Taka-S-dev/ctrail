#include "node.h"

static int ExecNode08(PlanState *node)
{
    return node->kind + 8;
}

void InitNode08(PlanState *ps)
{
    ps->exec = ExecNode08;
}
