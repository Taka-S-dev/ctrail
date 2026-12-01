#ifndef LIST_H
#define LIST_H

#define container_of(ptr, type, member) ((type *)((char *)(ptr) - offsetof(type, member)))
#define list_entry(ptr, type, member) container_of(ptr, type, member)
#define list_first_entry(ptr, type, member) list_entry((ptr)->next, type, member)
#define list_next_entry(pos, member) list_entry((pos)->member.next, typeof(*(pos)), member)
#define list_for_each_entry(pos, head, member) \
	for (pos = list_first_entry(head, typeof(*pos), member); &pos->member != (head); \
	     pos = list_next_entry(pos, member))

#define FIRST(h) list_first_entry(h, struct item, link)

#endif

// want expand-depth 1 -- list_for_each_entry(p, h, link) = for (p = list_first_entry(h, typeof(*p), link); &p->link != (h); p = list_next_entry(p, link))
// want expand-depth 2 -- FIRST(h) = list_entry((h)->next, struct item, link)
// want expand-keep list_entry -- FIRST(h) = list_entry((h)->next, struct item, link)
// want expand-keep container_of -- FIRST(h) = container_of((h)->next, struct item, link)
// want expand-depth 0 -- FIRST(h) = ((struct item *)((char *)((h)->next) - offsetof(struct item, link)))
