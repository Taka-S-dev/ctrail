struct buf;
typedef int (*setup_fn)(struct buf *b, int n);
struct ops {
	int (*setup)(struct buf *b, int n);
	int (*other)(struct buf *b);
};
extern int buf_setup(struct buf *b, int n);
long (*not_same)(struct buf *b, int n);
#define SETUP(b) buf_setup((b), 0)
struct hooks {
	setup_fn on_setup;
};
