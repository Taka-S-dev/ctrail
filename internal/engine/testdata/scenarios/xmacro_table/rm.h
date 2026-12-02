struct rdata {
	const char *name;
	void (*redo)(int);
	void (*desc)(int);
};

struct rdesc {
	const char *name;
	void (*desc)(int);
};

void a_redo(int x);
void b_redo(int x);
void a_desc(int x);
void b_desc(int x);

#define R_ENTRY(id, name, redo, desc) id,
enum rids {
#include "rlist.h"
};
#undef R_ENTRY
