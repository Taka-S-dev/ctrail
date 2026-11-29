/* 位置で並べた表の書き方: 名前の後ろの属性、表の中の #ifdef */
#define __read_mostly

struct fops {
    int (*open)(int);
    int (*read)(int);
    int (*write)(int);
};

static int d_open(int x) { return x; }
static int d_read(int x) { return x; }
static int d_write(int x) { return x; }
static int f_open(int x) { return x; }
static int f_read(int x) { return x; }
static int f_read_compat(int x) { return x; }
static int f_write(int x) { return x; }

static struct fops d_ops __read_mostly = { d_open, d_read, d_write };

static struct fops f_ops = {
    f_open,
#ifdef CONFIG_NEW
    f_read,
#else
    f_read_compat,
#endif
    f_write,
};

static int g_open(int x) { return x; }
static int g_read(int x) { return x; }
static int g_read_old(int x) { return x; }
static int g_write(int x) { return x; }

static struct fops g_ops = {
    g_open,
#if 0
    g_read_old,
#else
    g_read,
#endif
    g_write,
};

int go(struct fops *o)
{
    return o->read(1) + o->write(2);
}

// want targets read fops = d_read f_read g_read
// want targets write fops = d_write f_write g_write
