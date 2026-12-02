/* refs --held: 書き込みの行ごとに、その行で持っているロック */
struct zone { int lock; int nr; };

void spin_lock(int *l);
void spin_unlock(int *l);

void set_locked(struct zone *z)
{
    spin_lock(&z->lock);
    z->nr = 1;
    spin_unlock(&z->lock);
}

void set_bare(struct zone *z)
{
    z->nr = 3;
}

// want refs-held nr = set_locked:&z->lock(spin) set_bare:-
