#ifndef FLAGS_H
#define FLAGS_H

/* カーネルの BIT(n) のような関数形式のマクロで書いた定数 */
#define BIT(nr) (((1UL)) << (nr))
#define F_FIN BIT(0)
#define F_SYN BIT(1)
#define F_ACK ((unsigned long)BIT(4))

// want macro-profile -- F_SYN = 2
// want macro-profile -- F_ACK = 16
// want value 2 F_ = F_SYN

#endif
