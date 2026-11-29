#include "bio.h"

static int file_write(const char *buf, int len) { return len; }
static int file_read(char *buf, int len) { return len; }

static const BIO_METHOD methods_file = {
    1,
    "file, plain", /* a comma inside a string */
    file_write,
    file_read,
};
