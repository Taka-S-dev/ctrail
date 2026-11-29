/* 同じ行に別の型の同じ名前のメンバーが並ぶ */
struct A { int state; };
struct B { int state; };

int sum_ab(struct A *a, struct B *b)
{
    return a->state + b->state;
}

int sum_ba(struct A *a, struct B *b)
{
    return b->state + a->state;
}

void copy_ab(struct A *a, struct B *b)
{
    a->state = b->state;
}

int only_a(struct A *a)
{
    return a->state;
}

// want refs-type-any state A = sum_ab sum_ba copy_ab only_a
// want refs-type-any state B = sum_ab sum_ba copy_ab
// want refs-type state A = copy_ab
