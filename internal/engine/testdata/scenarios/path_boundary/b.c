/* 行き先を名前で入れている所が無い関数ポインタ（実行時に組み立てる表など） */
struct hooks {
    void (*on_done)(int);
};

void finish(int code)
{
    (void)code;
}

void run(struct hooks *h)
{
    h->on_done(0);
}

// want path run finish = none
// want path-bounds run finish = on_done
