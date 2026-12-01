/* 経路が無いとき、探索が先へ進めなかった呼び出しを種類ごとに言う: ツリーに定義の無い関数、
   定義の無い大文字の名前（外のマクロ）、## で名前を組み立てて呼ぶマクロ、外の関数に渡した関数 */
#define CALL_OP(name) do_##name(0)

int register_cb(int (*cb)(int));

void target(void)
{
}

static int on_event(int x)
{
    return x;
}

static void helper(void)
{
    ext_func(3);
}

void start(void)
{
    ext_func(1);
    helper();
    EXT_MACRO(2);
    CALL_OP(thing);
    register_cb(on_event);
}

// want path start target = none
// want path-stops start target = callback:register_cb:on_event outside:ext_func:2 outside_macro:EXT_MACRO pasted:CALL_OP
