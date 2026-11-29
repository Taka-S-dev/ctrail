#include "bio.h"

static int mem_write(const char *buf, int len) { return 0; }
static int mem_read(char *buf, int len) { return 0; }

static const struct bio_method methods_mem[] = {
    { 2, "mem", mem_write, mem_read },
};

// want targets bread BIO_METHOD = file_read mem_read
// want targets bwrite bio_method = file_write mem_write
