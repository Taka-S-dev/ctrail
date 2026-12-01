#define PREFIX ptab
static void *ptab_allocate(int n);
#include "table.h"

static void *ptab_allocate(int n)
{
	return (void *) 0 + n;
}

/* 型紙が名前を作っても、型紙の中で使わなければ、ここでは「たぶん」にとどまる */
static void ptab_release(void *p)
{
	(void) p;
}

/* 型紙が作らない名前 */
static void ptab_forgotten(void)
{
}

void *use(int n)
{
	return grow(n);
}

// want unused user.c = ptab_forgotten
