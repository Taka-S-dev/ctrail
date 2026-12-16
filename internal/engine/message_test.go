package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/unicode"
)

// 番号から、リソースの文（Shift-JIS と UTF-16、言語ごと）と、使い方ごとの行を引く
func TestMessage(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ja, _ := japanese.ShiftJIS.NewEncoder().String("LANGUAGE LANG_JAPANESE, SUBLANG_DEFAULT\nSTRINGTABLE\nBEGIN\n    MSG_LOW_BATTERY \"電池が残りわずかです\"\n    MSG_LONG\n        \"長い名前\"\nEND\n")
	en, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String("LANGUAGE LANG_ENGLISH, SUBLANG_ENGLISH_US\r\nSTRINGTABLE\r\nBEGIN\r\n    MSG_LOW_BATTERY \"Battery low\"\r\nEND\r\n")
	write("res/ja.rc", ja)
	write("res/en.rc", en)
	write("res/num.rc", "STRINGTABLE\nBEGIN\n  205 \"by number\"\nEND\n")
	write("res/app.properties", "MSG_PROP=from properties\n")
	write("res/app.json", "{ \"MSG_PROP\": \"from json\" }\n")
	write("res/cache.json", "{\"nodes\":[{\"id\":\"MSG_PROP\",\"x\":1,\"label\":\"unrelated\"}]}\n")
	write("res/ev.mc", "MessageId=1\nSymbolicName=MSG_EVENT\nLanguage=English\nService started.\n.\nLanguage=Japanese\nStarted (ja)\n.\n")
	write("ids.h", "#define MSG_LOW_BATTERY 101\n#define MSG_LONG 102\n#define PACK(l, r) ((l) | (r))\n#define MSG_NUM 205\n#define MSG_PROP 3\n#define MSG_EVENT 4\nenum err { ERR_OK, ERR_LOW_BATTERY = -5, ERR_PLAIN, ERR_NONE };\nvoid show_box(int);\nint check(int);\n")
	write("a.c", `#include "ids.h"
static const struct { int err; int msg; } map[] = {
    { ERR_LOW_BATTERY, MSG_LOW_BATTERY },
};
static const struct { int err; const char *s; } names[] = {
    { PACK(0, ERR_PLAIN), "plain text" },
};
int open_it(int k)
{
    if (k < 0)
        return ERR_LOW_BATTERY;
    return ERR_OK;
}
void report(int k)
{
    int r = open_it(k);
    if (r == ERR_LOW_BATTERY)
        show_box(MSG_LONG);
    r = ERR_LOW_BATTERY;
    show_box(MSG_LOW_BATTERY);
    show_box(
        MSG_NUM);
    check(r);
}
`)
	for _, tool := range []string{"rg", "gtags", "ctags"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	e.Index(context.Background(), IndexOptions{Gtags: true, Ctags: true}, nil)
	ask := func(name string) MessageResult {
		t.Helper()
		r, err := e.Message(context.Background(), MessageOptions{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	texts := func(ts []MessageText) string {
		var out []string
		for _, x := range ts {
			s := x.Text + "/" + x.Lang
			if x.ByValue {
				s += "/value"
			}
			out = append(out, s)
		}
		return strings.Join(out, "|")
	}
	for name, want := range map[string]string{
		"MSG_LOW_BATTERY": "Battery low/ENGLISH|電池が残りわずかです/JAPANESE",
		"MSG_LONG":        "長い名前/JAPANESE",
		"MSG_NUM":         "by number//value",
		"MSG_PROP":        "from json/|from properties/",
		"MSG_EVENT":       "Service started./English|Started (ja)/Japanese",
	} {
		if got := texts(ask(name).Texts); got != want {
			t.Errorf("%s: texts %q, want %q", name, got, want)
		}
	}
	r := ask("ERR_LOW_BATTERY")
	if r.Value != "-5" || r.Def == nil || r.Def.File != "ids.h" {
		t.Errorf("value %q def %+v", r.Value, r.Def)
	}
	kinds := map[string]int{}
	for _, u := range r.Uses {
		kinds[u.Kind]++
	}
	if len(r.Uses) != 4 || kinds["table"] != 1 || kinds["returned"] != 1 || kinds["compared"] != 1 || kinds["set"] != 1 {
		t.Errorf("uses %v: %+v", kinds, r.Uses)
	}
	var links []string
	for _, l := range r.Links {
		s := l.Name
		if l.Near {
			s += "(near)"
		}
		links = append(links, s)
	}
	if got := strings.Join(links, " "); got != "MSG_LOW_BATTERY MSG_LONG(near)" {
		t.Errorf("links %q", got)
	}
	if l := ask("ERR_PLAIN").Links; len(l) != 1 || strings.Join(l[0].Literals, "") != "plain text" {
		t.Errorf("literal in the same row: %+v", l)
	}
	u := ask("MSG_NUM").Uses
	if len(u) != 1 || u[0].Kind != "passed" || u[0].To != "show_box" {
		t.Errorf("a call split over two lines: %+v", u)
	}
	if h := ask("ERR_NONE").Hint; !strings.Contains(h, "no text found") {
		t.Errorf("hint %q", h)
	}
	if h := ask("ERR_LOW_BATERY").Hint; !strings.Contains(h, "ERR_LOW_BATTERY") {
		t.Errorf("hint for an unknown name %q", h)
	}
}
