/* 入れ子の初期化子: 関数は外側の型ではなく、メンバーの型のメンバーに入る */
struct inner_ops {
    int (*read)(int);
};

struct other_ops {
    int (*read)(int);
};

struct outer {
    int id;
    struct inner_ops ops;
};

static int my_read(int x) { return x; }
static int other_read(int x) { return -x; }

static struct outer o = { .id = 1, .ops = { .read = my_read } };
static struct other_ops oo = { .read = other_read };

int call_nested(struct outer *p)
{
    return p->ops.read(1);
}

// want callers2 my_read = o>call_nested
// want refs-type read inner_ops = o

/* 構造体の変数の . を通した代入 */
static int r2(int x) { return x + 2; }

void setup_local(void)
{
    struct other_ops lo;
    lo.read = r2;
}

// want targets read other_ops = other_read r2
// want targets read inner_ops = my_read
