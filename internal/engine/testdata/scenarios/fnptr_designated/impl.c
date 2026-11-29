#include "ops.h"

static int my_read(int n)
{
    return n;
}

static int my_write(int n)
{
    return -n;
}

const struct ops my_ops = {
    .read = my_read,
    .write = my_write,
};

// want targets read ops = my_read
// want targets write ops = my_write
// want callers my_read = my_ops
