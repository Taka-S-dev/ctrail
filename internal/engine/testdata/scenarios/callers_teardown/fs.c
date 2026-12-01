/* 表を外す関数（unregister）に渡す行と、#define の本体の中の使用は登録ではない */
struct fs_type {
	int (*init_ctx)(int);
};

int register_fs(struct fs_type *t);
int unregister_fs(struct fs_type *t);

static int my_init_ctx(int x)
{
	return x;
}

static struct fs_type my_fs = {
	.init_ctx = my_init_ctx,
};

#define IS_MY_FS(t) ((t) == &my_fs)

static int fs_init(void)
{
	return register_fs(&my_fs);
}

static void fs_exit(void)
{
	unregister_fs(&my_fs);
}

int fs_module(int up)
{
	if (up)
		return fs_init();
	fs_exit();
	return 0;
}

// want callers-kind my_init_ctx 3 = my_fs:table fs_init:ptr fs_exit:teardown IS_MY_FS:define fs_module:call
