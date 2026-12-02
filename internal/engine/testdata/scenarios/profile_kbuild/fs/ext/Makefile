# SPDX-License-Identifier: GPL-2.0
obj-$(CONFIG_EXT) += ext.o

ext-y := super.o
ext-$(CONFIG_VERITY) += verity.o
ifeq ($(CONFIG_DEBUGFS),y)
ext-y += debug.o
else
ext-y += nodebug.o
endif
obj-$(subst m,y,$(CONFIG_ODD)) += odd.o
