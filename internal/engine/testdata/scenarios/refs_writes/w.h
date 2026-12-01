/* 呼び出しを通した書き込み: 組み込みの表（WRITE_ONCE、atomic_inc、memcpy）と、
   本体で引数へ書き込む #define。アドレスを本体の分からない関数へ渡すものは
   「書くかもしれない」として別に数える */
struct tid { int blk; int off; };
struct tuple { struct tid t_self; int len; int count; };
struct other { struct tid t_self; int count; };

/* 指す先へ書き込むマクロ（&x を渡すと x への書き込み） */
#define TID_SET(p, b, o) \
	((p)->blk = (b), (p)->off = (o))
/* 読むだけのマクロ */
#define TID_BLOCK(p) ((p)->blk)
/* 引数そのものへ書き込むマクロ */
#define STORE(x, v) ((x) = (v))
/* 本体の分からない関数へ渡すだけのマクロ */
#define CLEAR_VIA(p) tid_clear(p)

void tid_clear(struct tid *p);
/* 引数が const のポインタ: 読むだけ */
int tid_cmp(const struct tid *a, const struct tid *b);

/* 本体の短い関数: 本体を読み、指す先へ書き込むと分かる */
static inline void tid_init(struct tid *p)
{
	p->blk = 0;
	p->off = 0;
}
int use(int v);
