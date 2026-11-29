#include "node.h"

static int run_plan(PlanState *ps)
{
    int sum = 0;
    for (int i = 0; i < 3; i++)
        sum += ExecProcNode(ps);
    return sum;
}

static int execute(PlanState *ps)
{
    return run_plan(ps);
}

int main(void)
{
    PlanState ps;
    return execute(&ps);
}

// want path main ExecNode11 = main>execute>run_plan>ExecProcNode>ExecNode11
// want path-conf main ExecNode11 = medium
