#include "rm.h"

#define R_ENTRY(id, name, redo, desc) \
	{ name, redo, desc },

struct rdata rtable[] = {
#include "rlist.h"
};
#undef R_ENTRY

void replay(int id) { rtable[id].redo(id); }
void show(int id) { rtable[id].desc(id); }

// want targets redo rdata = a_redo b_redo
// want targets desc rdata = a_desc b_desc
// want targets-def redo rdata = a_redo@a.c b_redo@b.c
// want callers a_redo = rtable
// want callers2 a_redo = rtable>replay
// want path replay a_insert = replay>a_redo>a_insert
// want impact a_insert = a_redo rtable replay
