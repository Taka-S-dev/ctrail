/* メンバーの名前をそのままマクロに渡す（中で offsetof を取る）使い方。型は言えないので
   「たぶん」として数え、場所を出す。offsetof(struct T, m) なら型は T */
#include <stddef.h>

struct sbi { int max_scan; int min_scan; };
struct attr { int offset; };

#define ATTR_OFFSET(_name, _struct, _el) \
	static struct attr attr_##_name = { .offset = offsetof(struct _struct, _el) }
#define RW_ATTR_SBI(_name, _el) ATTR_OFFSET(_name, sbi, _el)

RW_ATTR_SBI(max, max_scan);

int scan_limit(struct sbi *s)
{
	return s->max_scan;
}

int min_off(void)
{
	return offsetof(struct sbi, min_scan);
}

// want refs-type-any max_scan sbi = scan_limit
// want refs-maybe max_scan sbi = attr.c:12
// want refs-type-any min_scan sbi = min_off
// want impact-untyped max_scan sbi = attr.c:12
