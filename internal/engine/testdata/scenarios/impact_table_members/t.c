/* 表に別のメンバーから何度届いても、届いたメンバーごとに、それを通して呼ぶ所を辿る */
struct am {
	int (*ins)(int);
	int (*ins_spec)(int);
	int (*multi)(int);
	int (*upd)(int);
};

int put(int x) { return x; }
int h_insert(int x) { return put(x); }
int h_multi(int x) { return put(x); }
int h_update(int x) { return put(x); }
int am_insert(int x) { return h_insert(x); }
int am_insert_spec(int x) { return h_insert(x); }
int am_update(int x) { return h_update(x); }

static const struct am methods = {
	.ins = am_insert,
	.ins_spec = am_insert_spec,
	.multi = h_multi,
	.upd = am_update,
};

int t_insert(struct am *a, int x) { return a->ins(x); }
int t_insert_spec(struct am *a, int x) { return a->ins_spec(x); }
int t_multi(struct am *a, int x) { return a->multi(x); }
int t_update(struct am *a, int x) { return a->upd(x); }

/* 同じ関数が 1 つの表の 2 つのメンバーに入っている */
struct ops2 {
	int (*a)(int);
	int (*b)(int);
};
int both(int x) { return x; }
static const struct ops2 two = {
	.a = both,
	.b = both,
};
int call_a(struct ops2 *o) { return o->a(1); }
int call_b(struct ops2 *o) { return o->b(1); }

// want impact h_insert = am_insert am_insert_spec methods t_insert t_insert_spec
// want impact put = h_insert h_multi h_update am_insert am_insert_spec am_update methods t_insert t_insert_spec t_multi t_update
// want impact both = two call_a call_b
// want impact-how both = two:table call_a:calls-->a-of call_b:calls-->b-of
