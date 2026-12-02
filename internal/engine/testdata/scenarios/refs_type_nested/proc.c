/* 名前の無い入れ子の struct のメンバー（postgres の PGPROC.vxid.lxid）。外の型で聞いても、
   `外の型.メンバー` で聞いても、その中のメンバーへの書き込みとして数える */
typedef int LocalTransactionId;

typedef struct PGPROC {
    struct {
        int procNumber;
        LocalTransactionId lxid;
    } vxid;
    int xmin;
} PGPROC;

typedef struct SeqTableData {
    LocalTransactionId lxid;
} SeqTableData;

#define LocalTransactionIdIsValid(lxid) ((lxid) != 0)

PGPROC *MyProc;

void proc_start(void)
{
    MyProc->vxid.lxid = 1;
}

void proc_clear(PGPROC *proc)
{
    proc->vxid.lxid = 0;
}

void seq_set(SeqTableData *elm)
{
    elm->lxid = 2;
}

/* 同じ名前のローカルをマクロに渡すのは、メンバーの名前を渡しているのではない */
int local_check(void)
{
    LocalTransactionId lxid;

    lxid = MyProc->vxid.lxid;
    return LocalTransactionIdIsValid(lxid);
}

/* 初期化子が次の行へ続くローカルの宣言と、宣言子の並びが次の行へ続く宣言 */
void multi_line(int is_temp, PGPROC *a, PGPROC *b)
{
    PGPROC *p = is_temp ?
        a
        : b;
    int xmin,
        other;

    p->xmin = 3;
    xmin = 0;
    other = LocalTransactionIdIsValid(xmin);
    (void) other;
}

// want refs-type lxid PGPROC = proc_start proc_clear
// want refs-type lxid PGPROC.vxid = proc_start proc_clear
// want refs-type lxid SeqTableData = seq_set
// want refs-type xmin PGPROC = multi_line
// want refs-maybe lxid PGPROC =
// want refs-maybe xmin PGPROC =
// want refs-empty lxid BufferDesc = 4 write(s) of lxid, none as a member of BufferDesc; member uses seen in: PGPROC.vxid (2), SeqTableData (1); e.g. `refs lxid --assign --type PGPROC.vxid`
// want refs-empty lxid recv:Foo = 4 write(s) of lxid, none through Foo; receivers seen: MyProc->vxid (1), elm (1), proc->vxid (1); e.g. `refs lxid --assign --receiver 'MyProc->vxid'`
