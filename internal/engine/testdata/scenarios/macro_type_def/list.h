/* 型を作る関数形のマクロ（openssl の STACK_OF）。これを戻り値に書いた関数を、索引は
   マクロの名前の関数として載せる */
#define STACK_OF(t) struct stack_st_##t

struct item;

// want def STACK_OF = list.h
