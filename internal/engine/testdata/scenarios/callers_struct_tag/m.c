/* 関数と同じ名前の構造体のタグ（Linux の struct ext4_map_blocks と ext4_map_blocks()） */
struct map_blocks {
	int lblk;
	int len;
};

int map_blocks(int *h, struct map_blocks *map, int flags);

int map_blocks(int *h, struct map_blocks *map, int flags)
{
	(void)h;
	return map->len + flags;
}

static int overwrite_io(int len)
{
	struct map_blocks map;
	int n = (int)sizeof(struct map_blocks);

	map.lblk = 0;
	map.len = len + n;
	return map_blocks(0, &map, 0);
}

static int only_declares(void)
{
	struct map_blocks m;

	m.len = 1;
	return m.len;
}

int write_iter(int len)
{
	return overwrite_io(len) + only_declares();
}

// want callers map_blocks = overwrite_io
// want callers-kind map_blocks = overwrite_io:call
// want callers-arg map_blocks 3 = 0
// want path write_iter map_blocks = write_iter>overwrite_io>map_blocks
// want path-conf write_iter map_blocks = high

/* タグだけで使われる static 関数は使われていない */
struct dead_helper {
	int x;
};

static int dead_helper(int x)
{
	return x;
}

int uses_tag(void)
{
	struct dead_helper d;

	d.x = 1;
	return d.x + (int)sizeof(struct dead_helper);
}

// want unused m.c = dead_helper
