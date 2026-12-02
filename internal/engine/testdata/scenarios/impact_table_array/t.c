/* 構造体の配列の表: 関数の入っているメンバーを通す呼び出しだけが関数に届く */
struct f_sm {
	void (*sm_init)(void);
	int (*sm_read)(int);
	int (*sm_exists)(int);
};

void md_init(void) { }
int md_read(int b) { return b; }
int md_exists(int b) { return b; }

static const struct f_sm smsw[] = {
	{ md_init, md_read, md_exists },
};

#define NSM (sizeof(smsw) / sizeof(smsw[0]))

void sm_init(void) { int i; for (i = 0; i < NSM; i++) smsw[i].sm_init(); }
int sm_exists(int w, int b) { return smsw[w].sm_exists(b); }
int sm_read(int w, int b) { return smsw[w].sm_read(b); }
int sm_count(void) { return (int) (sizeof(smsw) / sizeof(smsw[0])); }
const struct f_sm *sm_get(int w) { return &smsw[w]; }

int top_read(void) { return sm_read(0, 1); }
int top_exists(void) { return sm_exists(0, 1); }

/* 表の名前を比べる・入れるだけで、メンバーを通して呼ぶ所の無い表 */
struct fops {
	int (*read_it)(int);
	int (*write_it)(int);
};
int blk_read(int x) { return x; }
static const struct fops blk_fops = { .read_it = blk_read };
struct file { const struct fops *f_op; };
int is_blk(struct file *f) { return f->f_op == &blk_fops; }
void open_blk(struct file *f) { f->f_op = &blk_fops; }
int blk_write(struct file *f) { return f->f_op->write_it(1); }

// want impact md_read = smsw sm_read top_read
// want impact-how md_read = smsw:table sm_read:calls-->sm_read-of top_read:calls
// want impact-tables md_read = smsw:sm_read:members=2:other=2
// want impact blk_read = blk_fops
// want impact-tables blk_read = blk_fops:read_it:other=2:nocalls=fops.read_it
// want sig-through md_read = t.c:20:1
// want sig-through blk_read =
