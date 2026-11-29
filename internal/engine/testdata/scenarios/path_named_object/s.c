/* 名前の付いた表そのもの（idle_class.pick）を通す呼び出しは、その表に入っている関数に
   しか届かない。表はマクロで宣言することもある（Linux の DEFINE_SCHED_CLASS） */
struct sched_class {
    int (*pick)(int);
};

#define DEFINE_CLASS(name) const struct sched_class name##_class

int pick_idle(int x)
{
    return x;
}

int pick_rt(int x)
{
    return x + 1;
}

int pick_fair(int x)
{
    return x + 2;
}

DEFINE_CLASS(idle) = {
    .pick = pick_idle,
};

DEFINE_CLASS(rt) = {
    .pick = pick_rt,
};

static const struct sched_class fair_class = {
    .pick = pick_fair,
};

int pick_next(int x)
{
    return idle_class.pick(x);
}

int pick_any(const struct sched_class *c, int x)
{
    return c->pick(x);
}

int pick_fair_only(int x)
{
    return fair_class.pick(x);
}

// want path pick_next pick_idle = pick_next>pick_idle
// want path pick_next pick_rt = none
// want path pick_any pick_rt = pick_any>pick_rt
// want path pick_fair_only pick_fair = pick_fair_only>pick_fair
// want path pick_fair_only pick_idle = none
