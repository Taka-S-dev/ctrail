static int helper(int x)
{
    return x * 2;
}

int fb(void)
{
    return helper(2);
}

// want callers helper@b.c = fb
// want path fc helper@b.c = fc>fb>helper
// want callees fb = helper
