#ifndef EXEC_H
#define EXEC_H
#define NULL ((void *) 0)

typedef void (*ExecutorRun_hook_type) (int n);
typedef int (*planner_hook_type) (int q);
typedef int (*unused_hook_type) (int q);

extern ExecutorRun_hook_type ExecutorRun_hook;
extern planner_hook_type planner_hook;
extern void (*shmem_hook) (int size);

#endif
