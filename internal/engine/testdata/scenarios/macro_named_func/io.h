/* 関数と同じ名前の関数形マクロ（libc の putchar）と、関数を書くマクロ */
int putc(int c, void *f);
#define putchar(c) putc(c, 0)
#define DEFINE_ONCE(f) static int f(void)

// want def DEFINE_ONCE = io.h
