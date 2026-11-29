/* マクロで宣言した表（Linux の DEFINE_SCHED_CLASS(fair) = { ... }）と、名前の付いた表を
   受け手にした呼び出し（idle_sched_class.pick(...)） */
struct sched_class {
    int (*pick)(int cpu);
};

/* 同じ名前のメンバーを持つ別の型（メンバーの名前だけでは型が決まらない） */
struct other_class {
    int (*pick)(int cpu);
};

#define DEFINE_SCHED_CLASS(name) \
const struct sched_class name##_sched_class \
	__aligned(8)

extern const struct sched_class idle_sched_class;

static int pick_fair(int cpu)
{
    return cpu;
}

static int pick_idle(int cpu)
{
    return -cpu;
}

static int pick_other(int cpu)
{
    return 0;
}

DEFINE_SCHED_CLASS(fair) = {
    .pick = pick_fair,
};

DEFINE_SCHED_CLASS(idle) = {
    .pick = pick_idle,
};

static struct other_class oc = {
    .pick = pick_other,
};

int pick_any(const struct sched_class *c, int cpu)
{
    return c->pick(cpu);
}

int pick_idle_only(int cpu)
{
    return idle_sched_class.pick(cpu);
}

// want targets pick sched_class = pick_fair pick_idle
// want indirect-to pick_any = pick>pick_fair pick>pick_idle
// want indirect-to pick_idle_only = pick>pick_idle
// want targets-at sched.c:52 = pick_idle
// want callers2 pick_idle = >pick_any >pick_idle_only
// want callers2 pick_fair = >pick_any
