#include "w.h"

int tid_cmp(const struct tid *a, const struct tid *b)
{
	return a->blk - b->blk;
}
