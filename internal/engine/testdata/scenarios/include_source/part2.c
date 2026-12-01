/* host.c が取り込む。同じ単位の part.c の static を呼ぶ */
static int from_part2(int v)
{
	return shared_one(v);
}
