/* exec_insert から wal_insert へは、直接の呼び出しで 3 段（get_id、assign_id を通る）。
   関数ポインタを通る同じ長さの経路（tbl_insert、ops->insert、heap_ins）もあるが、直接の
   経路を返す（postgres の ExecInsert -> GetCurrentTransactionId -> AssignTransactionId -> XLogInsert） */
struct table_ops {
    void (*insert)(int v);
};

extern const struct table_ops heap_ops;

void wal_insert(int x)
{
    (void)x;
}

void tbl_insert(const struct table_ops *ops, int v)
{
    ops->insert(v);
}

void assign_id(void)
{
    wal_insert(1);
}

int get_id(void)
{
    assign_id();
    return 1;
}

void exec_insert(void)
{
    tbl_insert(&heap_ops, get_id());
    f00();
    f01();
    f02();
    f03();
    f04();
    f05();
    f06();
    f07();
    f08();
    f09();
    f10();
    f11();
    f12();
    f13();
    f14();
    f15();
    f16();
    f17();
    f18();
    f19();
    f20();
    f21();
    f22();
    f23();
    f24();
    f25();
    f26();
    f27();
    f28();
    f29();
    f30();
    f31();
    f32();
    f33();
    f34();
    f35();
    f36();
    f37();
    f38();
    f39();
}

// want path exec_insert wal_insert = exec_insert>get_id>assign_id>wal_insert
// want path-conf exec_insert wal_insert = high
