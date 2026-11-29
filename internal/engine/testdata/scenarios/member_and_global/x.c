/* 同じ名前が struct のメンバーで、static 変数でもある（postgres の currentCommandId） */
struct state {
	int cid;
};

static int cid;

void set_global(void) { cid = 1; }
void set_member(struct state *s) { s->cid = 2; }
void copy_in(struct state *s) { cid = s->cid; }
void copy_out(struct state *s) { s->cid = cid; }

// want refs-global cid = set_global copy_in
// want refs-as cid = set_global:var set_member:member copy_in:member,var copy_out:member,var
