#include "rm.h"

/* 同じ並びを別の形で取り込む表: 名前と desc だけ */
#define R_ENTRY(id, name, redo, desc) { name, desc },
static const struct rdesc dtable[] = {
#include "rlist.h"
};

void dump(int id) { dtable[id].desc(id); }

// want targets desc rdesc = a_desc b_desc
// want callers b_desc = rtable dtable
// want callers b_redo = rtable
