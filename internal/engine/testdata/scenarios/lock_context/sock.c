/* ロックを持って呼んでいるか、持ったまま抜ける道があるか */
struct sock { int lock; int n; };

int send_locked(struct sock *sk, int len)
{
    sk->n += len;
    return 0;
}

int send(struct sock *sk, int len)
{
    int ret;

    lock_sock(sk);
    ret = send_locked(sk, len);
    release_sock(sk);
    return ret;
}

int push(struct sock *sk)
{
    return send_locked(sk, 1);
}

int busy(struct sock *sk)
{
    int err = 0;

    spin_lock_irqsave(&sk->lock, flags);
    if (sk->n < 0)
        return -1;
    if (!mutex_trylock(&big))
        goto out;
    if (sk->n == 0) {
        err = -2;
        goto out_unlock;
    }
    sk->n--;
out_unlock:
    mutex_unlock(&big);
out:
    spin_unlock_irqrestore(&sk->lock, flags);
    return err;
}

/* 設定で足した取る・放す */
void custom(struct dev *d)
{
    dev_grab(d);
    poke(d);
    if (d->bad)
        return;
    dev_drop(d);
}

// want callers-held send_locked = push:- send:sk(sock)
// want locks-calls send = 15:send_locked:sk(sock)
// want locks-exits send =
// want locks-exits busy = 31:&sk->lock(spin)
// want locks-calls custom = 50:poke:d(dev)
// want locks-exits custom = 52:d(dev)
