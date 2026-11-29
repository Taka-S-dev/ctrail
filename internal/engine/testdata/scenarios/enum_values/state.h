#ifndef STATE_H
#define STATE_H

#define ST_BASE 0x10
#define ERR_LIB_SHIFT 8
#define ERR_R_FATAL (ERR_LIB_SHIFT << 2)

/* 名前で引く enum: 暗黙の数え上げ、マクロと前のメンバーを使う式、負の値 */
typedef enum hs_state {
	HS_BEFORE,			/* nothing sent yet,
						 * still waiting */
	HS_OK,
	HS_CR_HELLO = ST_BASE,
	HS_CR_CERT,
	HS_CW_DONE = HS_CR_CERT + 5,
	HS_ERR = -1,
	HS_NONE,
#ifdef HAVE_EXTRA
	HS_EXTRA,
#endif
	HS_LAST
} HS_STATE;

typedef enum hs_state hs_alias_t;

/* 無名の enum を typedef で引く */
typedef enum {
	MODE_A = 'a',
	MODE_B
} mode_t;

#define SSLX_R_BAD_LENGTH 271
#define SSLX_R_BAD_MAC 0x110
#define SSLX_R_FATAL (ERR_R_FATAL | 7)

// want enum HS_STATE = HS_BEFORE=0 HS_OK=1 HS_CR_HELLO=16 HS_CR_CERT=17 HS_CW_DONE=22 HS_ERR=-1 HS_NONE=0 HS_EXTRA=1 HS_LAST=?
// want enum hs_state = HS_BEFORE=0 HS_OK=1 HS_CR_HELLO=16 HS_CR_CERT=17 HS_CW_DONE=22 HS_ERR=-1 HS_NONE=0 HS_EXTRA=1 HS_LAST=?
// want enum hs_alias_t = HS_BEFORE=0 HS_OK=1 HS_CR_HELLO=16 HS_CR_CERT=17 HS_CW_DONE=22 HS_ERR=-1 HS_NONE=0 HS_EXTRA=1 HS_LAST=?
// want enum HS_CR_CERT = HS_BEFORE=0 HS_OK=1 HS_CR_HELLO=16 HS_CR_CERT=17 HS_CW_DONE=22 HS_ERR=-1 HS_NONE=0 HS_EXTRA=1 HS_LAST=?
// want enum mode_t = MODE_A=97 MODE_B=98
// want value 0x11 = HS_CR_CERT
// want value 17 = HS_CR_CERT
// want value 0 = HS_BEFORE HS_NONE
// want value -1 = HS_ERR
// want value 271 = SSLX_R_BAD_LENGTH
// want value 0x10f SSLX_R_ = SSLX_R_BAD_LENGTH
// want value 39 SSLX_R_ = SSLX_R_FATAL
// want value 272 SSLX_ = SSLX_R_BAD_MAC
// want value 1 HS_ = HS_OK HS_EXTRA

#endif
