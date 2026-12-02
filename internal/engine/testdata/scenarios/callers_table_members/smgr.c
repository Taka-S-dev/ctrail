/* 表を名前で使う関数のうち、上へ辿るのは関数の入っているメンバーを通す所だけ
   （impact と同じ決まり）。別のメンバーを呼ぶ関数は mdreadv の呼び出し元ではない */
struct f_smgr {
	void (*smgr_init)(void);
	void (*smgr_open)(int r);
	int (*smgr_readv)(int r);
};

static void mdinit(void) { }
static void mdopen(int r) { (void)r; }
static int mdreadv(int r) { return r; }

static const struct f_smgr smgrsw[] = {
	{
		.smgr_init = mdinit,
		.smgr_open = mdopen,
		.smgr_readv = mdreadv,
	},
};

void smgrinit(void)
{
	if (smgrsw[0].smgr_init)
		smgrsw[0].smgr_init();
}

void smgropen(int r)
{
	smgrsw[0].smgr_open(r);
}

int smgrreadv(int r)
{
	return smgrsw[0].smgr_readv(r);
}

/* 表の大きさを見るだけ。呼び出しの道ではないので上へは辿らない */
int smgrcount(void)
{
	return (int)(sizeof(smgrsw) / sizeof(smgrsw[0]));
}

int smgrread(int r) { return smgrreadv(r); }
void base_init(void) { smgrinit(); }
void open_rel(void) { smgropen(1); }
int count_user(void) { return smgrcount(); }

// want callers-kind mdreadv 3 = smgrsw:table smgrreadv:through smgrread:call smgrcount:ptr
