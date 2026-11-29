package search

import "testing"

func TestMacroMisread(t *testing.T) {
	cases := []struct {
		name, text, next string
		real             string
		ok               bool
	}{
		{"STACK_OF", "STACK_OF(X509) *CMS_get1_certs(CMS_ContentInfo *cms)", "", "CMS_get1_certs", true},
		{"STACK_OF", "const STACK_OF(X509) *OCSP_resp_get0_certs(const OCSP_BASICRESP *bs)", "", "OCSP_resp_get0_certs", true},
		{"STACK_OF", "static STACK_OF(CMS_CertificateChoices)", "**cms_get0_certificate_choices(CMS_ContentInfo *cms)", "cms_get0_certificate_choices", true},
		{"LHASH_OF", "LHASH_OF(CONF_VALUE) *CONF_load(LHASH_OF(CONF_VALUE) *conf, const char *file,", "", "CONF_load", true},
		// 本当の定義
		{"foo", "int foo(int a)", "{", "", false},
		{"foo", "foo(struct rq *rq)", "{", "", false},
		// 後ろの属性や const は別の関数ではない
		{"lock_it", "void lock_it(struct m *m) __acquires(m)", "{", "", false},
		{"get", "int get(void) const", "{", "", false},
		// マクロが関数を作る（SYSCALL_DEFINE3）: 次の行は本体
		{"SYSCALL_DEFINE3", "SYSCALL_DEFINE3(read, unsigned int, fd, char __user *, buf, size_t, count)", "{", "", false},
		// CRLF のファイル
		{"__acquires", "void __acquires(&ioc->lock)\r", "bfa_ioc_lock_and_poll(struct bfa_ioc *ioc)\r", "bfa_ioc_lock_and_poll", true},
		{"STACK_OF", "STACK_OF(CMS_RecipientEncryptedKey)", "*CMS_RecipientInfo_kari_get0_reks(CMS_RecipientInfo *ri)", "CMS_RecipientInfo_kari_get0_reks", true},
		// 列 0 にマクロの行が並ぶだけ
		{"BTF_ID_FLAGS", "BTF_ID_FLAGS(func, bpf_sock_destroy)", "BTF_KFUNCS_END(bpf_sk_iter_kfunc_ids)", "", false},
		{"PAGEFLAG", "PAGEFLAG(XenRemapped, xen_remapped, PF_NO_COMPOUND)", "TESTCLEARFLAG(XenRemapped, xen_remapped, PF_NO_COMPOUND)", "", false},
		// 後ろの属性のマクロ（Clang の thread safety の注釈）
		{"foo", "int foo(int a) REQUIRES(mu)", "{", "", false},
		{"Lock", "void Mutex::Lock() EXCLUSIVE_LOCK_FUNCTION(mu_) {", "", "", false},
		{"get", "int get(void) LOCKS_EXCLUDED(m);", "", "", false},
		// 次の行を読めないときは決めない
		{"STACK_OF", "STACK_OF(X)", "", "", false},
	}
	for _, c := range cases {
		next := func() string { return c.next }
		real, ok := MacroMisread(c.name, c.text, next)
		if real != c.real || ok != c.ok {
			t.Errorf("MacroMisread(%q, %q) = %q, %v; want %q, %v", c.name, c.text, real, ok, c.real, c.ok)
		}
	}
}

func TestMisreadCandidate(t *testing.T) {
	// 行末で終わる形は候補に残し、次の行を読んで決める（MacroMisread）
	yes := []string{
		"\t./a.c\t/^STACK_OF(X509) *f(void)$/;\"\tf\tline:3",
		"\t./a.c\t/^static STACK_OF(X)$/;\"\tf\tline:9\tfile:",
		"\t./a.c\t/^int STACK_OF(int a)$/;\"\tf\tline:3",
	}
	no := []string{
		"\t./a.c\t/^x = STACK_OF(a) + 1;$/;\"\tf\tline:3",
		"\t./a.c\t/^STACK_OF(X) {$/;\"\tf\tline:3",
		"\t./a.c\t42;\"\tf",
	}
	for _, r := range yes {
		if !misreadCandidate([]byte("STACK_OF"), []byte(r)) {
			t.Errorf("misreadCandidate(%q) = false, want true", r)
		}
	}
	for _, r := range no {
		if misreadCandidate([]byte("STACK_OF"), []byte(r)) {
			t.Errorf("misreadCandidate(%q) = true, want false", r)
		}
	}
}
