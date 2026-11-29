/* a #define in a .c file is visible only in that file */
#define head 1
#define LOCAL_LIMIT 99

// want expand LIST(head) = for (head = first; head; head = head->next)
