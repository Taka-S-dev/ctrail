void to(void)
{
}

static void helper(void)
{
    to();
}

void x(void)
{
    helper();
}

/* to をよく呼ぶ（上からの前線を大きくして、下から先に伸ばさせる） */
void c1(void) { to(); }
void c2(void) { to(); }
void c3(void) { to(); }
void c4(void) { to(); }
void c5(void) { to(); }
void c6(void) { to(); }
void c7(void) { to(); }
void c8(void) { to(); }
void c9(void) { to(); }
void c10(void) { to(); }

/* 直接の呼び出しだけで 5 段（既定の深さ 4 より長い） */
void f6(void) { }
void f5(void) { f6(); }
void f4(void) { f5(); }
void f3(void) { f4(); }
void f2(void) { f3(); }
void f1(void) { f2(); }
