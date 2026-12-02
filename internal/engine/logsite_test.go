package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ログの文からソースの行を引く。値の入った文、分けて書かれた文字列、エスケープ、
// PRIu64 のようなマクロ、訳の包み、前置きを出す関数、メッセージの表を、小さなツリーで確かめる。

var logTree = map[string]string{
	"md.c": `#include "elog.h"

/* could not open file "%s": %m の説明だけ */
static int
mdopen(const char *path, int fd)
{
	if (fd < 0)
		ereport(ERROR,
				(errcode_for_file_access(),
				 errmsg("could not open file "
						"\"%s\": %m", path)));
	return fd;
}

static void
tool_open(const char *progname, const char *path)
{
	fprintf(stderr, _("%s: could not open file \"%s\": %m\n"), progname, path);
}

static void
other(const char *path)
{
	elog(LOG, "could not open file \"%s\" for reading: %m", path);
}
`,
	"mm/cma.c": `#define pr_fmt(fmt) "cma: " fmt

static void cma_activate_area(struct cma *cma)
{
	pr_err("CMA area %s could not be activated\n", cma->name);
}

static void report_pct(double pct, void *addr)
{
	elog(LOG, "wrote buffers (%.1f%%) at %pad", pct, addr);
}
`,
	"xlog.c": `#include <inttypes.h>

void
assemble(uint64_t total_len, unsigned max)
{
	if (total_len > max)
		ereport(ERROR,
				errdetail_internal("WAL record would be %" PRIu64 " bytes (of maximum %u bytes)",
								   total_len, max));
}

static const char *const msgs[] = {
	gettext_noop("checkpoint request failed"),
};
`,
	"fs/super.c": `void
__ext4_error_inode(struct inode *inode, const char *function, unsigned int line, const char *fmt, ...)
{
	struct va_format vaf;

	printk(KERN_CRIT "EXT4-fs error (device %s): %s:%d: "
	       "inode #%lu: comm %s: %pV\n",
	       inode->i_sb->s_id, function, line, inode->i_ino,
	       current->comm, &vaf);
}

static int ext4_fill_super(struct super_block *sb)
{
	ext4_msg(sb, KERN_INFO, "mounted filesystem %pU %s with%s. "
		 "Quota mode: %s.", &sb->s_uuid,
		 sb_rdonly(sb) ? "ro" : "r/w", descr, ext4_quota_mode(sb));
	return 0;
}

void
__ext4_error_block(struct inode *inode, const char *function, unsigned int line, long block)
{
	printk(KERN_CRIT "EXT4-fs error (device %s): %s:%d: "
	       "inode #%lu: block %llu: comm %s: %pV\n",
	       inode->i_sb->s_id, function, line, inode->i_ino,
	       block, current->comm, &vaf);
}
`,
	"fs/namei.c": `static int
find_entry(struct inode *dir, long block)
{
	if (!uptodate(dir)) {
		EXT4_ERROR_INODE(dir,
				 "reading directory lblock %lu",
				 (unsigned long) block);
		return -5;
	}
	pr_warn("lblock %d is past the end\n", 3);
	return 0;
}
`,
	"ssl/ssl_err.c": `static const ERR_STRING_DATA SSL_str_reasons[] = {
    {ERR_PACK(ERR_LIB_SSL, 0, SSL_R_WRONG_SSL_VERSION), "wrong ssl version"},
    {ERR_PACK(ERR_LIB_SSL, 0, SSL_R_WRONG_VERSION_NUMBER),
    "wrong version number"},
    {0, NULL}
};
`,
	"ssl/rec.c": `int dtls_listen(SSL *s)
{
    SSLerr(SSL_F_DTLSV1_LISTEN, SSL_R_WRONG_VERSION_NUMBER);
    return 0;
}

int ssl3_get_record(SSL *s)
{
    if (s->version != 3) {
        SSLfatal(s, SSL_AD_PROTOCOL_VERSION, SSL_F_SSL3_GET_RECORD,
                 SSL_R_WRONG_VERSION_NUMBER);
        return -1;
    }
    return 1;
}
`,
}

func logEngine(t *testing.T) *Engine {
	t.Helper()
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	for name, body := range logTree {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func logsite(t *testing.T, e *Engine, text string) LogsiteResult {
	t.Helper()
	r, err := e.Logsite(context.Background(), LogsiteOptions{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) == 0 {
		t.Fatalf("%q: no hits (hint %q, pieces %v)", text, r.Hint, r.Pieces)
	}
	return r
}

func TestLogsiteJoinsLiteralsAndEscapes(t *testing.T) {
	e := logEngine(t)
	r := logsite(t, e, `ERROR:  could not open file "base/1/1259": No such file or directory`)
	h := r.Hits[0]
	// 分けて書かれた文字列と \" を戻して全部が合い、前置きの ERROR が ereport(ERROR) を選ぶ
	if h.File != "md.c" || h.Line != 10 || h.Func != "mdopen" || !h.Full {
		t.Fatalf("top hit %+v", h)
	}
	if h.Call != "ereport" || h.Inner != "errmsg" || h.Level != "ERROR" {
		t.Errorf("call %q inner %q level %q", h.Call, h.Inner, h.Level)
	}
	if h.Format != `could not open file "%s": %m` {
		t.Errorf("format %q", h.Format)
	}
	if strings.Join(h.When, ";") != "if fd < 0" {
		t.Errorf("when %v", h.When)
	}
	// コメントの中の同じ文は数えない。" for reading" の付く書式は全部は合わない
	for _, x := range r.Hits {
		if x.Line == 3 {
			t.Errorf("a comment was taken as a format: %+v", x)
		}
		if x.Func == "other" && x.Full {
			t.Errorf("the format with \" for reading\" matched whole: %+v", x)
		}
	}
	if len(r.Hits) < 2 || r.Hits[1].Func != "tool_open" {
		t.Fatalf("second hit: %+v", r.Hits)
	}
	// _() は訳の包みで、書式を受け取る呼び出しは fprintf
	if r.Hits[1].Call != "fprintf" || r.Hits[1].Inner != "" {
		t.Errorf("translated call: %+v", r.Hits[1])
	}
}

func TestLogsiteFormatInput(t *testing.T) {
	e := logEngine(t)
	r := logsite(t, e, `"could not open file \"%s\": %m"`)
	if !r.Format || r.Hits[0].Func != "mdopen" || !r.Hits[0].Full {
		t.Fatalf("format input: %+v", r)
	}
}

func TestLogsitePRIMacroAndValues(t *testing.T) {
	e := logEngine(t)
	r := logsite(t, e, "DETAIL:  WAL record would be 70000 bytes (of maximum 1020 bytes)")
	h := r.Hits[0]
	if h.File != "xlog.c" || h.Func != "assemble" || !h.Full || h.Inner != "errdetail_internal" {
		t.Fatalf("PRIu64: %+v", h)
	}
	if len(r.Hits) != 1 {
		t.Errorf("one statement read twice: %+v", r.Hits)
	}
	// %u に語は入らない
	r = logsite(t, e, "WAL record would be 70000 bytes (of maximum many bytes)")
	if r.Hits[0].Full {
		t.Errorf("a word matched %%u: %+v", r.Hits[0])
	}
	r = logsite(t, e, "checkpoint request failed")
	if r.Hits[0].File != "xlog.c" || r.Hits[0].Line != 13 || r.Hits[0].Call != "" {
		t.Errorf("gettext_noop: %+v", r.Hits[0])
	}
}

func TestLogsiteWrapperPrefix(t *testing.T) {
	e := logEngine(t)
	r := logsite(t, e, "EXT4-fs error (device sda1): ext4_find_entry:1455: inode #2: comm ls: reading directory lblock 0")
	if len(r.Hits) < 2 {
		t.Fatalf("hits %+v", r.Hits)
	}
	in, wrap := r.Hits[0], r.Hits[1]
	// 呼んだ側の文が先。前置きは __ext4_error_inode の %pV に入って出る
	if in.File != "fs/namei.c" || in.Line != 6 || in.Call != "EXT4_ERROR_INODE" || in.Inside == nil || in.Inside.File != "fs/super.c" || in.Inside.Line != 6 {
		t.Fatalf("inner %+v inside %+v", in, in.Inside)
	}
	if wrap.File != "fs/super.c" || wrap.Line != 6 || !wrap.Full || wrap.Level != "KERN_CRIT" || wrap.Call != "printk" {
		t.Fatalf("wrapper %+v", wrap)
	}
	if wrap.Format != "EXT4-fs error (device %s): %s:%d: inode #%lu: comm %s: %pV" {
		t.Errorf("wrapper format %q", wrap.Format)
	}
	r = logsite(t, e, "lblock 7 is past the end")
	if r.Hits[0].Call != "pr_warn" || r.Hits[0].Level != "warn" {
		t.Errorf("pr_warn: %+v", r.Hits[0])
	}
}

func TestLogsiteMessageTable(t *testing.T) {
	e := logEngine(t)
	r := logsite(t, e, "140027:error:1408F10B:SSL routines:ssl3_get_record:wrong version number:ssl/record/ssl3_record.c:331:")
	h := r.Hits[0]
	if h.File != "ssl/ssl_err.c" || h.Line != 4 || h.Key != "SSL_R_WRONG_VERSION_NUMBER" || h.Table != "SSL_str_reasons" {
		t.Fatalf("table entry %+v", h)
	}
	// ログの文に出ている関数（ssl3_get_record）の中の所が先
	if h.RaisedTotal != 2 || h.Raised[0].Func != "ssl3_get_record" || !strings.Contains(h.Raised[0].Text, "SSLfatal(") {
		t.Errorf("raised %+v", h.Raised)
	}
}

func TestLogPieces(t *testing.T) {
	got := logPieces(`could not open file "base/1/1259": No such file or directory`, false, 0)
	if strings.Join(got, "|") != "No such file or directory|could not open file" {
		t.Errorf("pieces %q", got)
	}
	// I/O はパスとして切らない
	got = logPieces("I/O error on device sdb1, logical block 42", false, 0)
	if len(got) == 0 || got[0] != "I/O error on device" {
		t.Errorf("pieces %q", got)
	}
}

// 長い断片が値を含んで見つからないときは、短い断片で探し直す（with 以降は %s の値）
func TestLogsiteRetriesShorterPieces(t *testing.T) {
	e := logEngine(t)
	r := logsite(t, e, "EXT4-fs (sda1): mounted filesystem 5f1b2c3d-1234-4cde-9abc-0123456789ab r/w with ordered data mode. Quota mode: none.")
	h := r.Hits[0]
	if h.File != "fs/super.c" || h.Func != "ext4_fill_super" || !h.Full || h.Level != "KERN_INFO" || h.Call != "ext4_msg" {
		t.Fatalf("top %+v (pieces %q)", h, r.Pieces)
	}
}

// %s に入った値が数字を含まないただの語でも、その前後の語の並びで探し当てる
func TestLogsitePlainWordValue(t *testing.T) {
	e := logEngine(t)
	for _, text := range []string{
		"[    0.123456] cma: CMA area reserved could not be activated",
		"CMA area foo could not be activated",
	} {
		r := logsite(t, e, text)
		h := r.Hits[0]
		if h.File != "mm/cma.c" || !h.Full {
			t.Errorf("%q: top %+v (pieces %q)", text, h, r.Pieces)
		}
	}
}

// 文字の % は書式として見せるとき %% に戻す。%pad（カーネルの %p の小文字の印）は 1 つの値
func TestLogsiteFormatKeepsPercentAndKernelPointer(t *testing.T) {
	e := logEngine(t)
	r := logsite(t, e, "wrote buffers (7.5%) at 0x00000000ffe00000")
	h := r.Hits[0]
	if h.Format != "wrote buffers (%.1f%%) at %pad" || !h.Full {
		t.Errorf("top %+v", h)
	}
}

// 書式が値（%s:）で始まり、貼られたのが文字の部分の途中だけでも当てる。合わない文字列が
// あるときは「どの文字列にも無い」と言わない
func TestLogsitePieceInsideLiteral(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("rg is not installed")
	}
	root := t.TempDir()
	src := `static void tcp_syn_flood_action(const char *proto, unsigned port)
{
	net_info_ratelimited("%s: Possible SYN flooding on port %pI4:%u. %s.\n",
			     proto, &addr, port, msg);
}
`
	if err := os.WriteFile(filepath.Join(root, "tcp_input.c"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Possible SYN flooding", "SYN flooding on port", "Possible SYN flooding on port"} {
		r := logsite(t, e, text)
		if h := r.Hits[0]; h.File != "tcp_input.c" || h.Line != 3 || r.Hint != "" {
			t.Errorf("%q: top %+v hint %q", text, h, r.Hint)
		}
	}
	r, err := e.Logsite(context.Background(), LogsiteOptions{Text: "Possible SYN flooding 12345 at port"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) == 0 && (strings.Contains(r.Hint, "no string literal") || !strings.Contains(r.Hint, "tcp_input.c:3")) {
		t.Errorf("hint %q", r.Hint)
	}
}
