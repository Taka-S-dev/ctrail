/* ## がマクロからマクロへ渡って名前を作る（ATTR が ATTR_PERM に渡し、そこで
   _pfx##_name##_show になる）。key_desc_show は使われている。key_other_show は誰も作らない */
#define ATTR_PERM(_pfx, _name, _perm) \
	int (*_pfx##_name##_ptr)(void) = _pfx##_name##_show

#define ATTR(_pfx, _name) ATTR_PERM(_pfx, _name, 0644)

static int key_desc_show(void)
{
	return 1;
}

static int key_other_show(void)
{
	return 2;
}

ATTR(key_, desc);

/* 使われない印のフラグの中の定義は、コンパイルされない */
#ifdef NOT_USED
static int never_built(void)
{
	return 3;
}
#endif

// want unused y.c = key_other_show never_built
// want unused-out y.c = never_built
