/* --read は書き込みの裏返し。x++ と += は読みと書きの両方、&x はアドレス。
   --type では、読まれている出現の受け手の型で決める */
struct conn { int count; int other; };
struct peer { int count; };

int count;

void set_only(struct conn *c)
{
	c->count = 0;
	count = 1;
}

int reader(struct conn *c)
{
	return c->count;
}

void bump(struct conn *c)
{
	c->count++;
}

void add(struct conn *c, int n)
{
	c->count += n;
}

void addr(struct conn *c)
{
	watch(&c->count);
}

/* 左はローカル（変数）への書き込み、右は peer のメンバーの読み出し */
void copy_from_peer(struct peer *p)
{
	count = p->count;
}

/* conn のメンバーへの書き込みで、右は変数の count の読み出し */
void copy_to_conn(struct conn *c)
{
	c->count = count;
}

// want refs-read count = reader:read bump:read,write add:read,write addr:addr copy_from_peer:read,write copy_to_conn:read,write
// want refs-read count conn = reader:read bump:read,write add:read,write addr:addr
// want refs-read count peer = copy_from_peer:read
// want refs-read-global count = copy_to_conn:read
// want refs-read-group count conn = 4
