/* typeof: struct ではない型は、その型を答える（「見つからない」と言わない） */
struct kobject { const char *name; int refs; };
struct kset { struct kobject kobj; };

int use(struct kset *kset)
{
    return kset->kobj.name[0] + kset->kobj.refs;
}

// want typeof-type k.c:7 kset->kobj.name = const_char_*
// want typeof-type k.c:7 kset->kobj = struct:kobject
