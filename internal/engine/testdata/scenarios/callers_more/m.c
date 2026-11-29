/* 同じ関数の中で 2 回呼ぶ: 呼び出し元は 1 行にまとめても、2 回目の引数も数える */
void put(int v)
{
}

void twice(void)
{
    put(1);
    put(2);
}

void once(void)
{
    put(3);
}

// want callers put = once twice
// want callers-arg put 1 = 1 2 3
