/* 書き込まれているのはローカルの len で、skb->len は読み出し。--type sk_buff の
   書き込みには入らない */
struct sk_buff { int len; };

int reads_only(struct sk_buff *skb, int off)
{
	int len = skb->len;
	len -= skb->len;
	len = skb->len - off;
	return len;
}

void writes(struct sk_buff *skb, int n)
{
	skb->len += n;
}

void copies(struct sk_buff *n, struct sk_buff *skb)
{
	n->len = skb->len;
}

// want refs-type len sk_buff = writes copies
// want refs-group-total len sk_buff = 2
