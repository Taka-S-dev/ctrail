/* 状態の遷移は WRITE_ONCE や、引数へ書き込む #define を通しても起きる */
#include "w.h"

enum st { ST_IDLE, ST_RUN, ST_DONE };
struct mach { enum st state; };

void start(struct mach *m)
{
	if (m->state == ST_IDLE)
		WRITE_ONCE(m->state, ST_RUN);
}

void finish(struct mach *m)
{
	m->state = ST_DONE;
}

void reset(struct mach *m)
{
	STORE(m->state, ST_IDLE);
}

// want states-via state = ST_IDLE>ST_RUN:WRITE_ONCE >ST_DONE:- >ST_IDLE:STORE
