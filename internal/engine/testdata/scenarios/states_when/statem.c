/* 同じ遷移元から、別の条件で別の状態へ移る（openssl の statem の s->hit）。
   遷移元を決めた case は from に出るので、条件には残さない */
enum hand_state {
    ST_BEFORE,
    ST_HELLO,
    ST_FINISHED,
    ST_CERT,
    ST_OK
};

struct ssl {
    enum hand_state hand_state;
    int hit;
};

int read_transition(struct ssl *s, int mt)
{
    switch (s->hand_state) {
    case ST_BEFORE:
        s->hand_state = ST_HELLO;
        return 1;
    case ST_HELLO:
        if (s->hit) {
            if (mt == 20)
                s->hand_state = ST_FINISHED;
        } else if (mt == 11) {
            s->hand_state = ST_CERT;
        }
        return 1;
    case ST_FINISHED:
        if (s->hand_state == ST_FINISHED)
            s->hand_state = ST_OK;
        return 1;
    }
    return 0;
}

// want states-when hand_state = ST_BEFORE>ST_HELLO: ST_HELLO>ST_FINISHED:if_s->hit;if_mt_==_20 ST_HELLO>ST_CERT:else_of_s->hit;if_mt_==_11 ST_FINISHED>ST_OK:
