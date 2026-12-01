#include "a.h"

int items(void)
{
    return PAGE_ITEMS + WIDE;
}

// want expand-profile -DBLOCK:8192 -- PAGE_ITEMS = (8192 / 64)
// want expand-profile -- PAGE_ITEMS = (BLOCK / 64)
// want macro-profile -DBLOCK:8192 -- PAGE_ITEMS = 128
// want macro-profile -- PAGE_ITEMS = ?
// want macro-profile -D__KERNEL__ -- WIDE = 17
// want macro-profile -U__KERNEL__ -- WIDE = 33
// want macro-profile -- WIDE = ?
// want enum-profile -DBLOCK:8192 -- slots = SLOT_NONE=0 SLOT_LAST=128
// want value-profile -DBLOCK:8192 -- 128 SLOT_ = SLOT_LAST
