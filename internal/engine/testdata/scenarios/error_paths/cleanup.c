#include <stdlib.h>

struct ctx {
	char *buf;
	int lock;
};

int setup(struct ctx *c, int n)
{
	char *p;
	int *q;
	int err = 0;

	p = malloc(n);
	if (!p)
		return -1;
	if (n > 64)
		goto free_p;
	q = calloc(n, sizeof(int));
	if (!q) {
		err = -2;
		goto free_p;
	}
	mutex_lock(&c->lock);
	if (n == 3) {
		err = -3;
		goto unlock;
	}
	if (n == 4)
		return -4;
	c->buf = p;
	free(q);
unlock:
	mutex_unlock(&c->lock);
	if (err)
		goto free_q;
	return 0;
free_q:
	free(q);
free_p:
	free(p);
	return err;
}

static int nested(int n)
{
	char *p = malloc(n);

	if (!p)
		return -1;
	if (n > 1) {
		if (n > 2) {
			goto out;
		}
	retry:
		n--;
		if (n > 5)
			goto retry;
	}
	free(p);
	return 0;
out:
	return n;
}

void *keep(int n)
{
	char *p = malloc(n);

	if (!p)
		return NULL;
	return p;
}

/* o == NULL は確保の失敗、obj_free は名前で後始末と分かる。return 0 は o を返さずに抜ける */
int wrap(int n)
{
	struct obj *o = malloc(n);

	if (o == NULL)
		goto err;
	if (n > 2)
		goto err;
	return 0;
err:
	obj_free(o);
	return -1;
}

// want exits-labels setup = unlock:1>- free_q:1>free_p free_p:2>-
// want exits-when setup = 16:if_!p 18:p;if_n_>_64 22:p;!(n_>_64);if_!q 27:p;!(n_>_64);q;if_n_==_3 30:p;!(n_>_64);q;!(n_==_3);if_n_==_4 36:if_err 37:!(err) 42:-
// want exits-leaks setup = 30:malloc:p 30:calloc:q 30:mutex_lock:c->lock
// want exits-labels nested = retry:1>- out:1>-
// want exits-leaks nested = 53:malloc:p
// want exits-leaks keep =
// want exits-leaks wrap = 84:malloc:o
