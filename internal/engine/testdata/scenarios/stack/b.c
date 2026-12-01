/* a.c と同じ名前の static の関数 */
static int helper(int x) { return x * 2; }
void other(void) { helper(3); }
