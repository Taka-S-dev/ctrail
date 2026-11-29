/* 関数 vacuum と、同じ名前のメンバー・引数（postgres の vacuum） */
struct usage { int vacuum; };
struct stats { struct usage worker; };

void vacuum(int x) { (void)x; }

void parallel_start(int vacuum, int n);

void reset(struct stats *s) { s->worker.vacuum = 0; }
void real(void) { vacuum(1); }

// want callers vacuum = real
