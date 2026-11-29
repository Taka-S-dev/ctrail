/* 受け手の型が辿れない関数ポインタの呼び出しを、メンバーの名前だけで表につなぐ */
struct ops {
    void (*run)(void);
};

/* 別の型にも同じ名前のメンバー run がある（名前から型を 1 つに決められない） */
struct other_ops {
    void (*run)(void);
};

struct ops *get_ops(void);

void target(void)
{
}

static const struct ops my_ops = {
    .run = target,
};

void caller(void)
{
    get_ops()->run();
}

struct ops *get_ops(void)
{
    return (struct ops *)&my_ops;
}

// want path caller target = caller>target
// want path-conf caller target = low
