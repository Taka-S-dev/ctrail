/* プロトタイプの引数と、トレースの宣言の中のタグ（登録ではない） */
struct map_blocks;
#define TP_PROTO(...) __VA_ARGS__
void trace_map(TP_PROTO(int *inode, struct map_blocks *map), int x);
int map_wrapper(int *inode, struct map_blocks *map,
		int flags);
