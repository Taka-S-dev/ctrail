#ifndef A_H
#define A_H
/* a.h と b.h は互いを取り込む（ガードがあるので壊れはしない） */
// want cycles-inc . = a.h+b.h
// want hub-headers . 3 = a.h:2:2 b.h:0:2 c.h:1:1
#include "b.h"
int fact(int n);
int leaf(int x);
int walk(int n);
#endif
