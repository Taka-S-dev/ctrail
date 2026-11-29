/* unrelated.h は #if 0 の中でしか取り込まない（取り込みではない） */
#if 0
#include "../lib/unrelated.h"
#endif
int helper(void);

int use_dead(void)
{
    return helper();
}

// want path-conf use_dead helper = medium
// want callee-conf use_dead = helper:low
