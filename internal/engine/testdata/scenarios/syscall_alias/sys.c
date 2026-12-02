/* def / path / stack: システムコールの別名を SYSCALL_DEFINEn の本体に当てる */
#define SYSCALL_DEFINE3(name, ...) long sys_##name(__VA_ARGS__)

int do_advise(int a) { return a; }

SYSCALL_DEFINE3(advise, int, a, int, b, int, c)
{
    return do_advise(a);
}

// want def sys_advise = sys.c
// want def __x64_sys_advise = sys.c
// want def SYSCALL_DEFINE3(advise) = sys.c
// want path __x64_sys_advise do_advise = __x64_sys_advise>do_advise
// want stack do_advise __x64_sys_advise = do_advise<__x64_sys_advise:direct
