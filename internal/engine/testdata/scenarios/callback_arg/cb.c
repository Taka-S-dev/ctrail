typedef void (*handler_t)(int);

static void on_event(int code) { (void)code; }

void fire(handler_t cb)
{
    cb(1);
}

int main(void)
{
    fire(on_event);
    return 0;
}

// want callers on_event = main
// want callers fire = main
// want callees fire = cb

static int by_id(const void *a, const void *b)
{
    return a < b;
}

void sort_all(int (*compar)(const void *, const void *), int n)
{
    if (n > 1)
        compar(0, 0);
}

void list(void)
{
    sort_all(by_id, 2);
}

// want callers2 on_event = main>fire
// want callers2 by_id = list>sort_all
// want callees sort_all = compar
