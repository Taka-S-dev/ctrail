/* 取り込みの連なり: base.h <- mid.h <- top.h <- far.h <- use.c */
int base;
// want includers-more inc/base.h 2 = 1
// want includers-more inc/base.h 4 = 0
// want includers inc/base.h 9 = inc/mid.h inc/top.h inc/far.h use.c
// want includers inc/base.h 0 = inc/mid.h inc/top.h inc/far.h use.c
// want includers-sources inc/base.h 0 = use.c
