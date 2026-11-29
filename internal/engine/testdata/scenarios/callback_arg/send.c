int send_buf(const char *buf, int len, int flags);

int a(void) { return send_buf("x", 1, 0); }
int b(char *p) { return send_buf(p,
                                 sizeof(*p) * 4, /* spans lines */
                                 0); }
int c(void) { return send_buf(0, 0, 1); }

// want callers-arg send_buf 2 = 1 sizeof(*p)*4 0
// want callers-arg send_buf 3 = 0 1
// want callers-arg send_buf 1 = "x" 0 p
// want callers-arg fire 1 = on_event
