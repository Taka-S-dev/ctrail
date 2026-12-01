/* static_assert は C11 では <assert.h> のマクロ。ツリーが自分で #define していれば展開する */
#define static_assert(expr, ...) __static_assert(expr, ##__VA_ARGS__, #expr)
#define __static_assert(expr, msg, ...) _Static_assert(expr, msg)

// want expand static_assert(a > 1, "x") = _Static_assert(a > 1, "x")
