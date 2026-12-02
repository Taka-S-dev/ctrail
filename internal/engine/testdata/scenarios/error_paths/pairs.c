/* 組の表の名前（AllocateFile と FreeFile）、確保したものを使うだけの条件、メンバーに入れた
   確保の持ち主 */
#include <stdio.h>
#include <stdlib.h>

struct rel { char *form; char *tuple; };
struct holder { char *buf; };

int read_init(const char *path, int n)
{
	FILE *fp = AllocateFile(path, "r");

	if (fp == NULL)
		return 0;
	if (n > 3)
		return 0;
	FreeFile(fp);
	return 1;
}

/* fread(p, ...) は確保の失敗を調べる条件ではない */
int read_into(FILE *f, int n)
{
	char *p = malloc(n);

	if (!p)
		return -1;
	if (fread(p, 1, n, f) != n)
		goto out;
	free(p);
	return 0;
out:
	return -2;
}

/* 外から来た物（引数）のメンバーに入れた確保は、この関数が放さないなら、その物が持ち主。
   直接入れても、変数に受けてから入れても同じに扱う */
int fill(struct rel *rel, FILE *f, int n)
{
	char *form;

	rel->tuple = malloc(n);
	if (fread(rel->tuple, 1, n, f) != n)
		goto bad;
	form = malloc(n);
	if (fread(form, 1, n, f) != n)
		goto bad;
	rel->form = form;
	if (n > 8)
		goto bad;
	return 0;
bad:
	return -1;
}

/* この関数が後始末でメンバーを放すなら、放さずに抜ける道に印を付ける */
int setup_holder(struct holder *h, int n)
{
	h->buf = malloc(n);
	if (!h->buf)
		return -1;
	if (n > 4)
		return -2;
	if (n > 2)
		goto free_buf;
	return 0;
free_buf:
	free(h->buf);
	return -3;
}

// want exits-leaks read_init = 16:AllocateFile:fp
// want exits-leaks read_into = 29:malloc:p
// want exits-leaks fill = 47:malloc:form
// want exits-leaks setup_holder = 63:malloc:h->buf
