/* ソースをソースに取り込む形（postgres の regexec.c が rege_dfa.c を取り込む） */
static int helper(int x);
static int ping(int v);

static int helper(int x)
{
	return x + 1;
}

static int pong(int v)
{
	if (v <= 0)
		return 0;
	return ping(v - 1);
}

#include "part.c"
#include "part2.c"

int api(void)
{
	return from_part(1) + from_part2(2) + pong(3);
}

// want callers helper@host.c = from_part
// want callee-conf from_part = helper:high shared_one:high
// want callers shared_one = from_part from_part2
// want unused . =
// want cycles . = ping+pong
