/* 関数ポインタを通る経路の側（postgres の heapam_tuple_insert）。このファイルは呼び出し元の
   一覧の先頭に来るので、heap_ins は wal_insert の呼び出し元の枠の中に入る */
struct table_ops {
    void (*insert)(int v);
};

void wal_insert(int x);

static void heap_ins(int v)
{
    wal_insert(v);
}

const struct table_ops heap_ops = {
    .insert = heap_ins,
};
