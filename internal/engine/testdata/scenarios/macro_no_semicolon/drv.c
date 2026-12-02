#include "host.h"

int drv_other(int n);

void drv_start(void)
{
    drv_online_wait(3);
    drv_other(1);
}

int drv_helper(void);

int drv_go(void)
{
    /* drv_lonely はコメントにしか出てこない */
    return drv_helper();
}
