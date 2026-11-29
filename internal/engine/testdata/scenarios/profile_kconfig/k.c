int counter;

void target(void) { }

void a_net(void)
{
#ifdef CONFIG_NET
    target();
    counter++;
#endif
}

void b_debug(void)
{
#ifdef CONFIG_DEBUG
    target();
    counter++;
#endif
}

void c_usb(void)
{
#if IS_ENABLED(CONFIG_USB)
    target();
#endif
}

void d_unknown(void)
{
#ifdef CONFIG_OTHER
    target();
#endif
}

void e_plain(void)
{
    target();
}

void f_else(void)
{
#ifdef CONFIG_DEBUG
    debug_only();
#else
    target();
#endif
}

void z_top(void)
{
    b_debug();
}

void goal(void) { }

void short_way(void)
{
    goal();
}

void long2(void)
{
    goal();
}

void long1(void)
{
    long2();
}

void entry(void)
{
#ifdef CONFIG_DEBUG
    short_way();
#endif
    long1();
}

// want callers target = a_net b_debug c_usb d_unknown e_plain f_else
// want callers-built target cfg:.config = a_net c_usb d_unknown e_plain f_else
// want callers-built target cfg:.config -DCONFIG_DEBUG = a_net b_debug c_usb d_unknown e_plain
// want callers-profile target cfg:.config = a_net:yes b_debug:no c_usb:yes d_unknown:unknown e_plain:- f_else:yes
// want callees-built f_else cfg:.config = target
// want refs-built counter cfg:.config = a_net
// want impact target = a_net b_debug c_usb d_unknown e_plain f_else z_top
// want impact-built target cfg:.config = a_net c_usb d_unknown e_plain f_else
// want path entry goal = entry>short_way>goal
// want path-built entry goal cfg:.config = entry>long1>long2>goal
// want ifdef-profile k.c:16 cfg:.config = inactive:CONFIG_DEBUG
// want ifdef-profile k.c:31 cfg:.config = unknown:CONFIG_OTHER
// want ifdef-profile k.c:24 cfg:.config = active:CONFIG_USB_MODULE
// want ifdef-profile k.c:45 cfg:.config = active:CONFIG_DEBUG
