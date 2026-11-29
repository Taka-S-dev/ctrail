/* 1 つ目の関数ポインタ（->read）は行き先が引けて越えられ、その先の 2 つ目（->dec）は
   行き先を入れている所が無い。途切れた所として言うのは 2 つ目 */
struct rec_ops {
    int (*dec)(int);
};

struct conn;

struct ops {
    int (*read)(struct conn *c);
};

struct conn {
    const struct ops *ops;
    const struct rec_ops *rec;
};

int finish(int x)
{
    return x;
}

static int real_read(struct conn *c)
{
    return c->rec->dec(1);
}

static const struct ops my_ops = { .read = real_read };

int api_read(struct conn *c)
{
    return c->ops->read(c);
}

// want path api_read finish = none
// want path-bounds api_read finish = dec
