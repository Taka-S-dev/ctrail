#define MYLIB_API
/* プロトタイプは使用ではない。API の印が付いた宣言は「たぶん」 */
int dead_fn(void);
MYLIB_API int api_fn(void);
int used_by_macro(void);
#define USE_IT() used_by_macro()
#define CALL(x) x##_fn()
