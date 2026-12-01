#include "w.h"

void set_direct(struct tuple *t)
{
	t->len = 1;
}

void set_once(struct tuple *t, int n)
{
	WRITE_ONCE(t->len, n);
}

void inc_atomic(struct tuple *t)
{
	atomic_inc(&t->count);
}

void read_once(struct tuple *t)
{
	use(READ_ONCE(t->len));
}

void put_tid(struct tuple *t)
{
	TID_SET(&(t->t_self), 1, 2);
}

void block_of(struct tuple *t)
{
	use(TID_BLOCK(&t->t_self));
}

void store_count(struct tuple *t)
{
	STORE(t->count, 3);
}

void clear_tid(struct tuple *t)
{
	tid_clear(&t->t_self);
}

void clear_via(struct tuple *t)
{
	CLEAR_VIA(&t->t_self);
}

void copy_tid(struct tuple *t, struct tid *d)
{
	memcpy(&t->t_self, d, sizeof(*d));
}

void copy_out(struct tuple *t, struct tid *d)
{
	memcpy(d, &t->t_self, sizeof(*d));
}

void other_set(struct other *o)
{
	TID_SET(&o->t_self, 0, 0);
}

void init_tid(struct tuple *t)
{
	tid_init(&t->t_self);
}

int same_tid(struct tuple *t, struct tid *d)
{
	return tid_cmp(&t->t_self, d);
}

// want refs-type len tuple = set_direct set_once
// want refs-type count tuple = inc_atomic store_count
// want refs-type t_self tuple = put_tid copy_tid init_tid
// want refs-maywrite t_self tuple = clear_tid clear_via
// want refs-type t_self other = other_set
// want refs-read len tuple = read_once:read
// want refs-read t_self tuple = block_of:addr clear_tid:addr clear_via:addr copy_out:addr same_tid:addr
// want refs-read count tuple = inc_atomic:read,write
// want refs-via count tuple = inc_atomic:atomic_inc store_count:STORE
// want refs-group-value len tuple = 1 n
