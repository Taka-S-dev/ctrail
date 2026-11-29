#include "node.h"

static int ExecNode02(PlanState *node)
{
    return node->kind + 2;
}

void InitNode02(PlanState *ps)
{
    ps->exec = ExecNode02;
}
