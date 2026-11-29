#include "inc/api.h"
int buf_setup(struct buf *b, int n)
{
	return n;
}
static struct ops default_ops = {
	buf_setup,
	0,
};
int use(struct buf *b)
{
	int (*fp)(struct buf *, int) = buf_setup;
	struct ops o;
	o.setup = buf_setup;
	buf_setup(b, 1);
	buf_setup(b,
		  2);
	return SETUP(b) + buf_setup(b) + (*fp)(b, 3) + o.setup(b, 4);
}

// want sig-calls buf_setup = b.c:15:2 b.c:16:2 b.c:18:1
// want sig-macros buf_setup = SETUP
