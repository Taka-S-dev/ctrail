/* top から sink へ 3 通りの経路がある（b1 を通る短いものと、a1、c1 を通る長いもの）。
   --all は途中の関数が違う経路を全部返し、--all なしは短い 1 本だけ */
int sink(int x) { return x + 1; }

int mid(int x) { return sink(x); }
int a1(int x) { return mid(x); }

int b1(int x) { return sink(x); }

int c2(int x) { return sink(x * 2); }
int c1(int x) { return c2(x); }

int lone(int x) { return x; }

int top(int x)
{
    return a1(x) + b1(x) + c1(x) + lone(x);
}

// want path top sink = top>b1>sink
// want path-all top sink 5 = top>b1>sink top>a1>mid>sink top>c1>c2>sink
// want path-all top sink 2 = top>b1>sink top>a1>mid>sink
// want path-all top lone 3 = top>lone
// want path-all lone sink 3 = none
