#ifndef FLAGS_H
#define FLAGS_H

#define OF_READ     0x0001
#define OF_WRITE    0x0002
#define OF_RW       (OF_READ | OF_WRITE)
#define OF_APPEND   (1 << 10)
#define OF_SYNC     0x0800

enum mode_bits {
	MB_A = 1,
	MB_B = 2,
	MB_C = 8,
};

#endif

// want value-bits 0x403 OF_ = OF_READ OF_WRITE OF_APPEND mask:OF_RW
// want value-bits 0x1403 OF_ = OF_READ OF_WRITE OF_APPEND mask:OF_RW rest:0x1000
// want value-bits 0xb MB_ = MB_A MB_B MB_C
// want value-bits 0x7 MB_ = MB_A MB_B rest:0x4
