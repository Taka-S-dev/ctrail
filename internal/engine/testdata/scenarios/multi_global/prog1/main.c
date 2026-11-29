/* 別々のプログラムが同じ名前の外部関数を持つ（どれに届くかはリンクで決まる） */
int init_hw(void);

int start(void)
{
    return init_hw();
}

int main(void)
{
    return start();
}

// want path main init_hw = main>start>init_hw
// want path-conf main init_hw = medium
// want path-conf main start = high
