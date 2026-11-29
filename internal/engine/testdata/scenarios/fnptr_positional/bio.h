struct bio_method {
    int type;
    const char *name;
    int (*bwrite)(const char *buf, int len);
    int (*bread)(char *buf, int len);
};
typedef struct bio_method BIO_METHOD;
