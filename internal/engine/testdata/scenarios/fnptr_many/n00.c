#include "node.h"

static int ExecNode00(PlanState *node)
{
    return node->kind + 0;
}

void InitNode00(PlanState *ps)
{
    ps->exec = ExecNode00;
}
