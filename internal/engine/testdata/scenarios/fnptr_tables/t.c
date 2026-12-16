#include "a.h"
const OPS g_ops[] = { { 1, p1 }, { 2, p2 } };
static const OPS m_ops[] = { ENTRY(1, p1), ENTRY(2, p3) };
static const OPS n_ops[] = {
    NAMED(1, p2),
    NAMED(2, p3),
};
PARSE_FN g_tbl[] = { p1, p2 };
static int (*s_tbl[2])(const char *) = { p1, p3 };
static PARSE_FN cast_tbl[] = { (PARSE_FN)p1, &p2, 0 };
static PARSE_FN idx_tbl[4] = { [1] = p2, [3] = p3 };
static const struct { int k; int (*run)(const char *); } anon[] = {
    { 1, p1 },
    { 2, p2 },
};

int by_table(int i) { return g_ops[i].parse("a"); }
int by_macro_rows(int i) { return m_ops[i].parse("a"); }
int by_named_rows(int i) { return n_ops[i].parse("a"); }
int by_array(int i) { return g_tbl[i]("a"); }
int by_static_array(int i) { return s_tbl[i]("a"); }
int by_deref_array(int i) { return (*g_tbl[i])("a"); }
int by_cast_array(int i) { return cast_tbl[i]("a"); }
int by_index_array(int i) { return idx_tbl[i]("a"); }
int by_anon(int i) { return anon[i].run("a"); }
int by_anon_deref(int i) { return (*anon[i].run)("a"); }
int by_row_pointer(int i) { const OPS *o = &g_ops[i]; return o->parse("a"); }
int by_local(int i)
{
    PARSE_FN f = g_tbl[i];
    return f("a");
}
int by_local_member(int i)
{
    PARSE_FN f;
    f = g_ops[i].parse;
    if (f)
        return f("a");
    return 0;
}
void init(CTX *c) { c->tbl[0] = p1; c->tbl[1] = p3; }
int by_chain(CTX *c, int i) { return c->ops[i].parse("a"); }
int by_member_array(CTX *c, int i) { return c->tbl[i]("a"); }
int not_calls(int i)
{
    int (*decl[2])(const char *);
    int n[2] = { 0, 1 };
    return n[i] + (n[0]) + (int)sizeof(decl[0]);
}

// want path by_table p1 = by_table>p1
// want path by_table p4 = none
// want path by_macro_rows p3 = by_macro_rows>p3
// want path by_named_rows p3 = by_named_rows>p3
// want path by_array p2 = by_array>p2
// want path by_array p3 = none
// want path by_static_array p3 = by_static_array>p3
// want path by_static_array p4 = none
// want path by_deref_array p2 = by_deref_array>p2
// want path by_cast_array p1 = by_cast_array>p1
// want path by_index_array p3 = by_index_array>p3
// want path by_anon p2 = by_anon>p2
// want path by_anon_deref p2 = by_anon_deref>p2
// want path by_row_pointer p2 = by_row_pointer>p2
// want path by_local p2 = by_local>p2
// want path by_local_member p2 = by_local_member>p2
// want path by_chain p2 = by_chain>p2
// want path by_chain p4 = none
// want path by_member_array p3 = by_member_array>p3
// want indirect by_array = g_tbl
// want indirect by_member_array = tbl
// want indirect by_anon_deref = run
// want indirect not_calls =
// want callees not_calls =
// want callees by_local = p1 p2
// want callees by_local_member = p1 p2
// want callers g_tbl = by_array by_deref_array
// want callers2 p4 = other_ops s_tbl>other_static
// want callers2 p3 = idx_tbl>by_index_array init m_ops>by_chain m_ops>by_macro_rows m_ops>by_named_rows m_ops>by_table n_ops>by_chain n_ops>by_macro_rows n_ops>by_named_rows n_ops>by_table s_tbl>by_static_array
