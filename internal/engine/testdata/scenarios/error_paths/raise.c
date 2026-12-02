#include <stdlib.h>

#define ERROR 21
#define LOG 15
#define KERN_ERR "<3>"
#define KERN_INFO "<6>"

static void deep_check(int v)
{
	if (v > 100)
		abort();
}

static void check_level(int elevel, int v)
{
	ereport(elevel, (errmsg("value %d", v)));
	elog(LOG, "only a log line");
	deep_check(v);
}

static int lookup(int key)
{
	if (key < 0)
		elog(ERROR, "negative key %d", key);
	check_level(ERROR, key);
	return key;
}

static void kernel_side(int *p)
{
	BUG_ON(!p);
	if (*p == 3)
		WARN_ON(1);
	pr_err("bad value\n");
	printk(KERN_INFO "fine\n");
	printk(KERN_ERR "broken\n");
}

static int tls_side(void *s, int len)
{
	if (len == 0) {
		ERR_raise(ERR_LIB_SSL, SSL_R_LENGTH_TOO_SHORT);
		return 0;
	}
	if (len > 10)
		SSLfatal(s, SSL_AD_DECODE_ERROR, SSL_R_LENGTH_TOO_LONG);
	SSLerr(SSL_F_TLS_SIDE, SSL_R_BAD_LENGTH);
	exit(0);
	return 1;
}

int entry(int key, int *p, void *s)
{
	kernel_side(p);
	tls_side(s, key);
	return lookup(key);
}

// want raises entry 1 = BUG:entry>kernel_side WARN:entry>kernel_side logs_an_error:entry>kernel_side openssl_error:entry>tls_side SSL_fatal:entry>tls_side ERROR:entry>lookup
// want raises entry 2 = BUG:entry>kernel_side WARN:entry>kernel_side logs_an_error:entry>kernel_side openssl_error:entry>tls_side SSL_fatal:entry>tls_side ERROR:entry>lookup level_from_variable:entry>lookup>check_level
// want raises entry 3 = BUG:entry>kernel_side WARN:entry>kernel_side logs_an_error:entry>kernel_side openssl_error:entry>tls_side SSL_fatal:entry>tls_side ERROR:entry>lookup level_from_variable:entry>lookup>check_level abort:entry>lookup>check_level>deep_check
// want raises-when lookup = elog:if_key_<_0 ereport:- abort:if_v_>_100
// want raises-when tls_side = ERR_raise:if_len_==_0 SSLfatal:!(len_==_0);if_len_>_10 SSLerr:!(len_==_0)
// want raises-level lookup ERROR = ERROR:lookup level_from_variable:lookup>check_level
// want raises-level lookup abort = abort:lookup>check_level>deep_check
