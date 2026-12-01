/* members は書かれた順に並べ、#if の条件を添える。--layout は自然な整列で並べる */
#ifndef LOCK_H
#define LOCK_H

#define NAMELEN 16
#define FLEXIBLE_ARRAY_MEMBER

typedef unsigned short uint16;
typedef unsigned int uint32;
typedef struct atomic_u32 { volatile uint32 value; } atomic_u32;
typedef struct waitlist { int head; int tail; } waitlist;

typedef struct Lock
{
	uint16		tranche;
	atomic_u32	state;
	waitlist	waiters;
#ifdef LOCK_DEBUG
	atomic_u32	nwaiters;
	struct Proc *owner;
#else
	int			spare;
#endif
	char		name[NAMELEN];
	unsigned	flags:3,
				kind:5;
	void		(*release)(struct Lock *l);
	union
	{
		int		i;
		char	c[6];
	}			u;
	char		data[FLEXIBLE_ARRAY_MEMBER];
} Lock;

struct opaque
{
	int			a;
	MYSTERY_T	m;
	int			b;
};

/* 宣言子の後ろの属性のマクロ（Linux の __nonstring、__counted_by） */
struct attrs
{
	int			len;
	char		label[16] __nonstring;
	int			__pad;
	char		*names __counted_by(len);
};

#endif

// want members Lock = tranche state waiters nwaiters:LOCK_DEBUG owner:LOCK_DEBUG spare:else-of-LOCK_DEBUG name[16] flags:3 kind:5 release:fp u{i,c[6]} data[0]
// want layout Lock lp64 = size:72 tranche@0 state@4 waiters@8 nwaiters@16 owner@24 spare@- name@32 flags@48.0 kind@48.3 release@56 u@64 data@72
// want layout Lock ilp32 = size:56 tranche@0 state@4 waiters@8 nwaiters@16 owner@20 spare@- name@24 flags@40.0 kind@40.3 release@44 u@48 data@56
// want layout opaque lp64 = stopped:m a@0 m@? b@m+0
// want members attrs = len label[16] __pad names
// want layout attrs lp64 = size:32 len@0 label@4 __pad@20 names@24
