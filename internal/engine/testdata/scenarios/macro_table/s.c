/* マクロで宣言した表（Linux の DEFINE_SCHED_CLASS(fair) = { ... }） */
struct sched_class {
    int (*pick_next)(int cpu);
};

#define DEFINE_SCHED_CLASS(name) const struct sched_class name##_sched_class

static int pick_next_fair(int cpu)
{
    return cpu;
}

DEFINE_SCHED_CLASS(fair) = {
    .pick_next = pick_next_fair,
};

int schedule_one(const struct sched_class *c, int cpu)
{
    return c->pick_next(cpu);
}

// want callers2 pick_next_fair = >schedule_one
