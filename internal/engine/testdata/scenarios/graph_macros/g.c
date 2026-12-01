/* 関数の範囲の頭がマクロの呼び出しと #define まで遡る形（Linux の ext4.h の
 * EXTN_FEATURE_FUNCS）と、ラッパーマクロ越しにしか呼ばれない関数（__ext4_new_inode） */
static int helper(int x)
{
	return x;
}

FEATURE_A(x)
#define FEATURE_FUNCS(ver) \
static inline int has_unknown_ext##ver##_features(int sb) \
{ \
	return helper(sb); \
}
FEATURE_FUNCS(2)
FEATURE_FUNCS(3)

static inline int has_compat_features(int sb)
{
	return sb != 0;
}

int __new_inode(int a, int b)
{
	return a + b + has_compat_features(a);
}

#define new_inode(a) __new_inode((a), 0)
#define new_inode_start(a, \
		b) __new_inode((a), (b))

int create_one(int x)
{
	return new_inode(x);
}

int make_dir(int x)
{
	return new_inode_start(x, 1);
}

int link_one(int x)
{
	return __new_inode(x, 2);
}

// want cycles . =
// want hubs-callers . 1 = __new_inode:3
