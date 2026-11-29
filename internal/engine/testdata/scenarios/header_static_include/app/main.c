/* helper はツリーの外のライブラリの関数。unrelated.h は取り込まない */
int helper(void);

int main(void)
{
    return helper();
}

// want path-conf main helper = medium
// want path-conf use_inc helper = high
// want path-conf use_deep helper = high
// want callee-conf main = helper:low
