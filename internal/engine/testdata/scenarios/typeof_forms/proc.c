/* 名前の無い union の中のメンバーと、関数ポインタのメンバーの型 */
struct proc_ops {
	int (*read)(int n);
};

typedef void (*report_cb)(int code);

struct callbacks {
	report_cb report;
};

struct entry {
	int count;
	union {
		const struct proc_ops *ops;
		long raw;
	};
	const struct callbacks *cb;
};

int use(struct entry *pde)
{
	pde->ops->read(1);
	pde->cb->report(2);
	return 0;
}

// want typeof proc.c:23 pde->ops = proc_ops
// want typeof proc.c:24 pde->cb->report = fp:report_cb
