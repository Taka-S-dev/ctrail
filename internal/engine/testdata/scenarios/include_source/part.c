/* host.c が取り込む。host.c の static を呼び、part2.c から呼ばれる static を持つ */
static int shared_one(int v)
{
	return v * 2;
}

static int ping(int v)
{
	return pong(v);
}

static int from_part(int v)
{
	return helper(v) + shared_one(v);
}
