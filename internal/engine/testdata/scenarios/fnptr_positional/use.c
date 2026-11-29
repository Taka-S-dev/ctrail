#include "bio.h"

int bio_read(const BIO_METHOD *m, char *buf, int n)
{
    return m->bread(buf, n);
}

// want callers2 file_read = methods_file>bio_read
// want callers2 mem_read = methods_mem>bio_read
// want path bio_read file_read = bio_read>file_read
