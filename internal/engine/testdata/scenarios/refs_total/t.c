/* 打ち切った一覧でも、全部で何件かが分かれば添える */
int x;
void a(void) { x = 1; }
void b(void) { x = 2; }
void c(void) { x = 3; }
void d(void) { x = 4; }
void e(void) { x = 5; }
int r(void) { return x; }
// want refs-total x 2 assign = 2/5
// want refs-total x 100 assign = 5/0
