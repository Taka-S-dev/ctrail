/* 受信処理。文字コードは Shift_JIS */
int decode(int x)
{
    return x; /* 戻り値はそのまま */
}

int recv_frame(int n)
{
    /* フレームを解く */
    return decode(n);
}

// want callers decode = recv_frame
// want callees recv_frame = decode
