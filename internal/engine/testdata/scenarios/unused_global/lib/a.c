#include "api.h"

int used_fn(void) { return 1; }

/* どこからも呼ばれない（ヘッダーのプロトタイプだけ） */
int dead_fn(void) { return 2; }

/* 自分を呼ぶだけ（再帰は使用ではない） */
int self_rec(int n) { return n ? self_rec(n - 1) : 0; }

int table_fn(void) { return 3; }
int exported_fn(void) { return 4; }
int dat_fn(void) { return 5; }
int api_fn(void) { return 6; }
int pasted_fn(void) { return 7; }
int asm_fn(void) { return 8; }
int used_by_macro(void) { return 9; }

/* static は --global の対象ではない */
static int local_fn(void) { return 10; }

int main(void)
{
    return used_fn() + CALL(pasted);
}

// want unused-global lib = dead_fn self_rec irish_ISO_close_env
// want unused-global-maybe lib = api_fn:declared asm_fn:named pasted_fn:a irish_ISO_create_env:a
