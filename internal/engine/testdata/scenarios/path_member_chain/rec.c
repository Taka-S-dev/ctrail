/* 受け手が 2 段のメンバー（s->method->enc_meth->enc）の関数ポインタを通す呼び出しが、
   マクロの呼び出しをたくさん並べた後ろにある（openssl の ssl3_get_record の形） */
struct enc_method {
    int (*enc)(int);
    int (*mac)(int);
};

/* 別の型にも同じ名前のメンバー enc がある */
struct other_method {
    int (*enc)(int);
};

struct method {
    const struct enc_method *enc_meth;
};

struct conn {
    const struct method *method;
};

#define REC_GET_A(s) ((s) + 1)
#define REC_GET_B(s) ((s) + 2)
#define REC_GET_C(s) ((s) + 3)
#define REC_GET_D(s) ((s) + 4)
#define REC_GET_E(s) ((s) + 5)
#define REC_GET_F(s) ((s) + 6)
#define REC_GET_G(s) ((s) + 7)
#define REC_GET_H(s) ((s) + 8)
#define REC_GET_I(s) ((s) + 9)
#define REC_GET_J(s) ((s) + 10)
#define REC_GET_K(s) ((s) + 11)
#define REC_GET_L(s) ((s) + 12)
#define REC_GET_M(s) ((s) + 13)
#define REC_GET_N(s) ((s) + 14)
#define REC_GET_O(s) ((s) + 15)
#define REC_GET_P(s) ((s) + 16)
#define REC_SET_A(s) ((s) - 1)
#define REC_SET_B(s) ((s) - 2)
#define REC_SET_C(s) ((s) - 3)
#define REC_SET_D(s) ((s) - 4)
#define REC_SET_E(s) ((s) - 5)
#define REC_SET_F(s) ((s) - 6)
#define REC_SET_G(s) ((s) - 7)
#define REC_SET_H(s) ((s) - 8)
#define REC_SET_I(s) ((s) - 9)
#define REC_SET_J(s) ((s) - 10)
#define REC_SET_K(s) ((s) - 11)
#define REC_SET_L(s) ((s) - 12)
#define REC_SET_M(s) ((s) - 13)
#define REC_SET_N(s) ((s) - 14)
#define REC_SET_O(s) ((s) - 15)
#define REC_SET_P(s) ((s) - 16)

int tls_enc(int x)
{
    return x + 1;
}

int tls_mac(int x)
{
    return x + 2;
}

int other_enc(int x)
{
    return x + 3;
}

/* メンバー enc_meth と同じ名前の関数（どこにも入れていない） */
int enc_meth(int x)
{
    return x;
}

static const struct enc_method tls_enc_data = { tls_enc, tls_mac };
static const struct other_method other_data = { .enc = other_enc };

int get_record(struct conn *s, int n)
{
    n = REC_GET_A(n) + REC_GET_B(n) + REC_GET_C(n) + REC_GET_D(n);
    n = REC_GET_E(n) + REC_GET_F(n) + REC_GET_G(n) + REC_GET_H(n);
    n = REC_GET_I(n) + REC_GET_J(n) + REC_GET_K(n) + REC_GET_L(n);
    n = REC_GET_M(n) + REC_GET_N(n) + REC_GET_O(n) + REC_GET_P(n);
    n = REC_SET_A(n) + REC_SET_B(n) + REC_SET_C(n) + REC_SET_D(n);
    n = REC_SET_E(n) + REC_SET_F(n) + REC_SET_G(n) + REC_SET_H(n);
    n = REC_SET_I(n) + REC_SET_J(n) + REC_SET_K(n) + REC_SET_L(n);
    n = REC_SET_M(n) + REC_SET_N(n) + REC_SET_O(n) + REC_SET_P(n);
    n = s->method->enc_meth->mac(n);
    return s->method->enc_meth->enc(n);
}

// want path get_record tls_enc = get_record>tls_enc
// want path-conf get_record tls_enc = medium
// want path get_record other_enc = none
// want path get_record enc_meth = none
