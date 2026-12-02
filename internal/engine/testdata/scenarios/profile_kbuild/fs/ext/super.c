void target(void) { }

void s_caller(void)
{
    target();
}

// want callers-profile target -DCONFIG_EXT -UCONFIG_VERITY -DCONFIG_DRV -UCONFIG_DEBUGFS = s_caller:- v_caller:no d_caller:no nd_caller:- o_caller:unknown n_caller:unknown m_caller:- t_caller:unknown
// want callers-profile target -DCONFIG_EXT_MODULE -UCONFIG_EXT -DCONFIG_VERITY = s_caller:- v_caller:- d_caller:unknown nd_caller:unknown o_caller:unknown n_caller:unknown m_caller:unknown t_caller:unknown
// want callers-built target -UCONFIG_EXT = m_caller t_caller
// want callers-built target -DCONFIG_EXT -UCONFIG_VERITY -UCONFIG_DRV = s_caller d_caller nd_caller o_caller n_caller t_caller
// want ifdef-profile fs/ext/verity.c:3 -DCONFIG_EXT -UCONFIG_VERITY = inactive:CONFIG_VERITY
// want ifdef-profile fs/ext/verity.c:3 -DCONFIG_VERITY = unknown:CONFIG_EXT
// want ifdef-profile fs/ext/verity.c:3 -DCONFIG_EXT -DCONFIG_VERITY = active:CONFIG_EXT,CONFIG_VERITY
// want callers-cond target = s_caller v_caller d_caller nd_caller o_caller n_caller m_caller t_caller:CONFIG_X(else)*
