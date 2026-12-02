struct table_am {
    void (*copy_data)(int rel);
    void (*scan)(int rel);
};

static void heap_copy_data(int rel) { (void)rel; }
static void heap_scan(int rel) { (void)rel; }

static const struct table_am heap_methods = {
    .copy_data = heap_copy_data,
    .scan = heap_scan,
};

/* 表を返すだけの関数。呼び出しの道ではない */
const struct table_am *get_heap_am(void)
{
    return &heap_methods;
}

struct rel { const struct table_am *am; };

/* 表のポインタを比べるだけ */
int is_heap(struct rel *r)
{
    return r->am == get_heap_am();
}

void open_rel(struct rel *r)
{
    r->am = get_heap_am();
}

/* 表のメンバーを通して呼ぶ所（本物の呼び出しの道） */
void copy_rel(struct rel *r, int rel)
{
    r->am->copy_data(rel);
}

void set_tablespace(struct rel *r)
{
    copy_rel(r, 1);
}

// want callers-kind heap_copy_data 4 = heap_methods:table get_heap_am:ptr copy_rel:through set_tablespace:call
