#define BUFFER_LOCK_UNLOCK 0
#define BUFFER_LOCK_EXCLUSIVE 2
#define Assert(x) ((void) 0)
#define START_CRIT_SECTION() (crit++)
#define END_CRIT_SECTION() (crit--)

int crit;
void LockBuffer(int buf, int mode);
void UnlockReleaseBuffer(int buf);
void log_change(int buf);
void spin_lock(int *l);
void spin_unlock(int *l);
int big_lock;

/* Returns a buffer that is locked exclusively. */
int get_locked_buffer(int rel)
{
	int buffer = rel + 1;

	LockBuffer(buffer, BUFFER_LOCK_EXCLUSIVE);
	return buffer;
}

void insert_tuple(int rel)
{
	int buffer;

	buffer = get_locked_buffer(rel);
	START_CRIT_SECTION();
	Assert(buffer > 0);
	log_change(buffer);
	END_CRIT_SECTION();
	UnlockReleaseBuffer(buffer);
}

void release_only(int buffer)
{
	UnlockReleaseBuffer(buffer);
}

void inner_work(void)
{
	log_change(0);
}

void outer_a(void)
{
	spin_lock(&big_lock);
	inner_work();
	spin_unlock(&big_lock);
}

// want locks-calls insert_tuple = 31:log_change:buffer(buffer),crit_section
// want locks-unheld insert_tuple =
// want locks-unheld release_only = 38
// want callers-held-outer log_change = insert_tuple:- inner_work:&big_lock(spin)(byouter_a)
