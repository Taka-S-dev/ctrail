package search

import (
	"strings"
	"testing"
)

func TestTokenizeCStrings(t *testing.T) {
	lines := []string{
		`/* "in a comment" */ x = "a \"b\"";`,
		`#define MSG "c" \`,
		`	"d" // "e"`,
		`y = L"w" 'q';`,
	}
	var got []string
	for _, tk := range TokenizeC(lines) {
		switch tk.Kind {
		case 's':
			got = append(got, "s:"+tk.Text)
		case 'P', 'E':
			got = append(got, string(tk.Kind))
		}
	}
	want := `s:a \"b\"|P|s:c|s:d|E|s:w`
	if strings.Join(got, "|") != want {
		t.Errorf("got %s\nwant %s", strings.Join(got, "|"), want)
	}
}

func TestDecodeCString(t *testing.T) {
	cases := map[string]string{
		`could not open \"%s\": %m\n`: "could not open \"%s\": %m\n",
		`tab\there \\ \x41\102`:       "tab\there \\ AB",
		`\001` + `3level`:             "3level", // KERN_ の印は表示されない
	}
	for in, want := range cases {
		if got := DecodeCString(in); got != want {
			t.Errorf("DecodeCString(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParsePrintf(t *testing.T) {
	ps := ParsePrintf("inode #%lu: %08x %.*s 100%% %pV %m %c")
	var got []string
	for _, p := range ps {
		if p.Spec != "" {
			got = append(got, p.Spec+"="+string(p.Class))
		} else {
			got = append(got, "'"+p.Lit+"'")
		}
	}
	want := "'inode #'|%lu=d|': '|%08x=x|' '|%.*s=s|' 100% '|%pV=s|' '|%m=m|' '|%c=c"
	if strings.Join(got, "|") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, "|"), want)
	}
	// カーネルの %p の小文字の印は、後ろの英数字ごと 1 つの値
	ps = ParsePrintf("at %pad, %ps+%pe.")
	got = nil
	for _, p := range ps {
		if p.Spec != "" {
			got = append(got, p.Spec)
		}
	}
	if strings.Join(got, "|") != "%pad|%ps|%pe" {
		t.Errorf("kernel pointer specs: %q", got)
	}
	if HasPrintfSpec("50% done") || !HasPrintfSpec("got %d rows") {
		t.Error("HasPrintfSpec")
	}
}
