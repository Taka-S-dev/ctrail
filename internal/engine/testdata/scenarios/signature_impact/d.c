#include "inc/api.h"
void install(struct hooks *h)
{
	h->on_setup = buf_setup;
}

// want sig-pointers buf_setup = *setup fp *setup_fn *on_setup
// want sig-stores buf_setup = b.c:7:table b.c:12:stores b.c:14:stores d.c:4:stores
