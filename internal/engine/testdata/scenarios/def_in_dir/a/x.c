/* 索引（gtags）は関数の foo だけを知っている。b の中に絞ったら、次の索引（ctags）が知る変数の foo を返す */
int foo(void)
{
	return 0;
}

// want def foo = a/x.c
// want def-in foo b = b/y.c
