#include "ops.h"

extern const struct ops my_ops;

int do_read(const struct ops *o, int n)
{
    return o->read(n);
}

int main(void)
{
    return do_read(&my_ops, 1);
}

// want indirect do_read = read
// want path main my_read = main>do_read>my_read
// want impact my_read = my_ops do_read main
// want callers2 my_read = my_ops>do_read
