#define STACK_OF(t) struct stack_st_##t

struct name;
STACK_OF(name) *build(void);

static STACK_OF(name) *
parse_names(const char *s,
            int flags)
{
    (void)s; (void)flags;
    return build();
}

int entry(void)
{
    return parse_names("x", 0) != 0;
}

// want callers build = parse_names
// want callers parse_names = entry
// want path entry build = entry>parse_names>build
