/* 取り込まれない別のファイルの、同じ名前の static */
static int helper(int x)
{
	return x;
}

int other_api(void)
{
	return helper(2);
}
