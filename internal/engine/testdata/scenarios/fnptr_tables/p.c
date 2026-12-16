#include "a.h"
int p1(const char *s) { return s[0]; }
int p2(const char *s) { return s[1]; }
int p3(const char *s) { return s[2]; }
int p4(const char *s) { return s[3]; }
struct other other_ops = { p4, 1 };
/* a static table of the same name as the one in t.c */
static PARSE_FN s_tbl[] = { p4 };
int other_static(int i) { return s_tbl[i]("a"); }
