#ifndef A_H
#define A_H

/* BLOCK は設定（configure やビルドのコマンド）が決める。ツリーに #define は無い */
#define PAGE_ITEMS (BLOCK / 64)

#ifdef __KERNEL__
#define MODE_FLAGS 0x10
#else
#define MODE_FLAGS 0x20
#endif

#define WIDE (MODE_FLAGS | 1)

enum slots {
	SLOT_NONE,
	SLOT_LAST = PAGE_ITEMS,
};

#endif
