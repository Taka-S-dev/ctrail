/* 表を入れた表（postgres の aio_handle_cbs）。表を添字で引くだけの関数は呼び出し元ではない */
struct cbs {
	void (*report)(int);
	void (*stage)(int);
};

struct entry {
	const struct cbs *cb;
	const char *name;
};

static void my_report(int x)
{
	(void)x;
}

static const struct cbs shared_cb = {
	.report = my_report,
};

static const struct entry all_cbs[] = {
	{.cb = &shared_cb, .name = "shared"},
};

int register_cb(int id)
{
	const struct entry *ce = &all_cbs[id];

	if (id >= 1)
		return -1;
	if (ce->cb->stage == 0)
		return -1;
	return 0;
}

void result_report(int id, int r)
{
	const struct entry *ce = &all_cbs[id];

	ce->cb->report(r);
}

void call_stage(int id)
{
	const struct entry *ce = &all_cbs[id];

	ce->cb->stage(id);
}

// want callers-kind my_report 3 = shared_cb:table all_cbs:table result_report:ptr result_report:through
