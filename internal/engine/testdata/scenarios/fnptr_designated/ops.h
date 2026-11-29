struct ops {
    int (*read)(int n);
    int (*write)(int n);
};
