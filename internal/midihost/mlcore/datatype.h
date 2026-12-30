/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef __MLCORE_DATATYPE_H
#define __MLCORE_DATATYPE_H

typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned int u32;
typedef unsigned long long u64;

typedef signed char s8;
typedef signed short s16;
typedef signed int s32;
typedef signed long long s64;

#ifdef BITS64
typedef u64 pint_t;
typedef s64 spint_t;
#else
typedef u32 pint_t;
typedef s32 spint_t;
#endif

#define OFFSETOF(S,F)	((pint_t)&((S *)0)->F)

#ifndef NULL
#define NULL ((void *)0)
#endif

typedef u32 retcode_t;

#define BSWAPW(X)	(X)
#define BSWAPD(X)	(X)
#define BSWAPQ(X)	(X)

#define SBSWAPW(X)	(X)
#define SBSWAPD(X)	(X)
#define SBSWAPQ(X)	(X)

/* Макросы для генерации кода */
#define PUTB(X)			{ *p++ = (X); }
#define PUTW(X)			{ PUTU16NAT(p, 0, (X)); p += 2; }
#define PUTD(X)			{ PUTU32NAT(p, 0, (X)); p += 4; }
#define PUTARRAY(X)		{ copyareab(p, (X), sizeof(X)); p += sizeof(X); }
#define PUTARRAYD(X)	{ copyaread(p, (X), (sizeof(X) >> 2)); p += sizeof(X); }

#endif
