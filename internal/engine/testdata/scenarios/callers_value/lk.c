#define BUFFER_LOCK_UNLOCK 0
#define BUFFER_LOCK_SHARE 1
#define BUFFER_LOCK_EXCLUSIVE 2
#define GIN_EXCLUSIVE BUFFER_LOCK_EXCLUSIVE
#define GIN_UNLOCK BUFFER_LOCK_UNLOCK

void LockBuffer(int buf, int mode)
{
}

void scan(int b)
{
	LockBuffer(b, BUFFER_LOCK_SHARE);
	LockBuffer(b, BUFFER_LOCK_UNLOCK);
	LockBuffer(b, BUFFER_LOCK_EXCLUSIVE);
}

void gin_split(int b)
{
	LockBuffer(b, GIN_UNLOCK);
	LockBuffer(b, GIN_EXCLUSIVE);
}

void raw(int b, int mode)
{
	LockBuffer(b, mode);
}

// want callers-value LockBuffer 2 BUFFER_LOCK_EXCLUSIVE = scan:15 gin_split:21
// want callers-value LockBuffer 2 2 = scan:15 gin_split:21
// want callers-value LockBuffer 2 GIN_.* = gin_split:20 gin_split:21
// want callers-value LockBuffer 2 mode = raw:26
