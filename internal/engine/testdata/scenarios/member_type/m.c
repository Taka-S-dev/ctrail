/* 同じ名前のメンバーが別の構造体にもある（state、len） */
struct conn { int state; };
struct timer { int state; };
typedef struct conn CONN;

struct session { struct conn c; };

void conn_open(CONN *c) { c->state = 1; }
void timer_start(struct timer *t) { t->state = 2; }
void session_reset(struct session *s) { s->c.state = 0; }

static const struct conn initial = { .state = 3 };

// want refs-type state CONN = conn_open session_reset initial
// want refs-type state timer = timer_start
// want impact-type state timer = timer_start
