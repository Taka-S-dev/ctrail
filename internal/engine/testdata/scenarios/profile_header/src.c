#include "include/pg_config.h"

void sink(void) { }

void s_ssl(void)
{
#ifdef HAVE_OPENSSL
    sink();
#endif
}

void s_gss(void)
{
#ifdef HAVE_GSSAPI
    sink();
#endif
}

void s_maybe(void)
{
#if SIZEOF_LONG == 8 && defined(USE_FOO)
    sink();
#endif
}

void s_never(void)
{
#if SIZEOF_LONG == 4 && defined(USE_FOO)
    sink();
#elif !defined(HAVE_OPENSSL)
    sink();
#endif
}

// want callers sink = s_ssl s_gss s_maybe s_never
// want callers-profile sink cfg:include/pg_config.h = s_ssl:yes s_gss:no s_maybe:unknown s_never:no
// want callers-built sink cfg:include/pg_config.h = s_ssl s_maybe
// want callers-built sink cfg:include/pg_config.h -DUSE_FOO -UHAVE_OPENSSL = s_maybe s_never
// want ifdef-profile src.c:22 cfg:include/pg_config.h = unknown:USE_FOO
// want ifdef-profile src.c:29 cfg:include/pg_config.h = inactive:SIZEOF_LONG
// want ifdef-profile src.c:31 cfg:include/pg_config.h = inactive:HAVE_OPENSSL
