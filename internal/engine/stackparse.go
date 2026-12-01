package engine

import (
	"regexp"
	"strconv"
	"strings"
)

// stackparse.go は貼り付けられたバックトレースを、関数名とファイル・行の並びに読む。
// 読む形: gdb の bt、AddressSanitizer などの報告、Valgrind、Linux カーネルの oops、
// WinDbg と Visual Studio の呼び出し履歴、addr2line -f の出力、名前だけの一覧。

// rawFrame は読んだフレームの 1 つ（まだ定義には当てていない）。
type rawFrame struct {
	Raw        string
	Func       string // 名前（引数・テンプレート引数・クローンの印を落としたもの）
	Clone      string // .isra.0 / .constprop.0 / .part.0 / .cold などのコンパイラが付けた印
	Offset     string // +0x12/0x40、+0x1c
	Module     string // カーネルのモジュール、Windows のモジュール、共有ライブラリ
	File       string // 書かれていたパス（ビルドした場所のままのことが多い）
	Line       int
	Unreliable bool // oops の `? ` の印（スタックに残っていただけの値かもしれない）
}

var (
	// AddressSanitizer など: `#0 0x4f8b2e in foo /src/x.c:123:5`
	reStackSan = regexp.MustCompile(`^#(\d+)\s+0x[0-9a-fA-F]+\s+in\s+(\S+)\s+(\S+?):(\d+)(?::\d+)?\s*$`)
	// gdb: `#1  0x0000 in foo (a=1) at src/x.c:12`、`#0  foo (a=1) at x.c:12`、
	// `#3  0x7f in bar () from /lib/libc.so.6`。AddressSanitizer の `in foo (/bin+0x12)` もここ
	reStackGdb     = regexp.MustCompile(`^#(\d+)\s+(?:0x[0-9a-fA-F]+\s+in\s+)?(.+?)\s*\((.*)$`)
	reStackGdbAt   = regexp.MustCompile(`\)\s+at\s+(\S+?):(\d+)\s*$`)
	reStackGdbFrom = regexp.MustCompile(`\)\s+from\s+(\S+)\s*$`)
	// gdb の引数の無い形: `#2  0x0000 in foo at x.c:12`（行の情報だけがあるとき）
	reStackGdbBare = regexp.MustCompile(`^#(\d+)\s+(?:0x[0-9a-fA-F]+\s+in\s+)?([A-Za-z_~][\w:~.<>]*)(?:\s+at\s+(\S+?):(\d+))?\s*$`)
	// Valgrind: `at 0x4C2B: foo (x.c:12)`、`by 0x4005: bar (in /lib/libc.so)`
	reStackVg = regexp.MustCompile(`\b(?:at|by)\s+0x[0-9A-Fa-f]+:\s+(\S+)\s+\((?:in\s+(\S+)|(\S+?):(\d+))\)`)
	// カーネル: `[<ffffffff8105a2a1>] foo+0x21/0x60 [mod]`、` ? foo+0x21/0x60`、
	// `RIP: 0010:foo+0x21/0x60`、`pc : foo+0x21/0x60`、展開した ` foo+0x21/0x60 fs/x.c:12`
	reStackOops = regexp.MustCompile(`(?:^|[\s:\]])(\?\s+)?([A-Za-z_][\w.]*)(\+0x[0-9a-fA-F]+/0x[0-9a-fA-F]+)(?:\s+\[([\w-]+)\])?(?:\s+([^\s()]+?\.\w+):(\d+))?`)
	// カーネルの頭の行（RIP / pc / lr）
	reStackOopsHead = regexp.MustCompile(`^\s*(RIP|EIP|pc|PC|lr|LR|NIP|LR)\s*:`)
	// 展開した新しい形: `foo (fs/x.c:123)`、`foo (fs/x.c:123) [mod]`
	reStackDecoded = regexp.MustCompile(`^\s*(\?\s+)?([A-Za-z_][\w.:]*)(?:\+0x[0-9a-fA-F]+/0x[0-9a-fA-F]+)?\s+\(([^()\s]+?):(\d+)(?::\d+)?\)`)
	// Windows: `app!foo+0x12 [c:\src\x.c @ 123]`、`app.exe!foo(int a=1) Line 123`
	reStackWin     = regexp.MustCompile(`([\w.\-]+)!([A-Za-z_~][\w:~]*(?:<[^>]*>)?)(\+0x[0-9a-fA-F]+)?`)
	reStackWinSrc  = regexp.MustCompile(`\[([^\]]+?)\s+@\s+(\d+)\]`)
	reStackWinLine = regexp.MustCompile(`\bLine\s+(\d+)\b`)
	// addr2line の行: `/src/x.c:123`、`x.c:123 (discriminator 2)`
	reStackFileLine = regexp.MustCompile(`^\s*(\S+?\.\w+):(\d+)\b`)
	// 名前だけの行の語
	reStackName = regexp.MustCompile(`^[A-Za-z_~][\w:~.]*(?:<[^>]*>)?(?:\(\s*[^()]*\))?$`)
	// クローンの印（.isra.0、.constprop.3、.part.1、.cold、.lto_priv.0、.llvm.123）
	reStackClone = regexp.MustCompile(`^([A-Za-z_~][\w:~]*)((?:\.(?:isra|constprop|part|cold|hot|lto_priv|llvm|clone|localalias|unlikely|specialized)(?:\.\d+)?)+)$`)
)

// parseStack は貼られた text を読み、内側（落ちた所）から外へ並べたフレームと、読んだ形の
// 名前を返す。名前だけの一覧は形が分からないので "names"。
func parseStack(text string) ([]rawFrame, string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	var frames []rawFrame
	var heads []rawFrame // カーネルの RIP / pc の行（Call Trace の頭と同じなら使わない）
	format := ""
	set := func(f string) {
		if format == "" {
			format = f
		}
	}
	for _, ln := range lines {
		s := strings.TrimSpace(stripLogPrefix(ln))
		if s == "" {
			continue
		}
		if m := reStackSan.FindStringSubmatch(s); m != nil {
			set("sanitizer")
			frames = append(frames, rawFrame{Raw: s, Func: m[2], File: m[3], Line: stackAtoi(m[4])})
			continue
		}
		if m := reStackGdb.FindStringSubmatch(s); m != nil {
			f := rawFrame{Raw: s, Func: m[2]}
			if a := reStackGdbAt.FindStringSubmatch(s); a != nil {
				f.File, f.Line = a[1], stackAtoi(a[2])
			} else if a := reStackGdbFrom.FindStringSubmatch(s); a != nil {
				f.Module = a[1]
			} else if mod, ok := sanModule(m[3]); ok {
				f.Module = mod
				set("sanitizer")
			}
			set("gdb")
			frames = append(frames, f)
			continue
		}
		if m := reStackGdbBare.FindStringSubmatch(s); m != nil {
			set("gdb")
			frames = append(frames, rawFrame{Raw: s, Func: m[2], File: m[3], Line: stackAtoi(m[4])})
			continue
		}
		if m := reStackVg.FindStringSubmatch(s); m != nil {
			set("valgrind")
			frames = append(frames, rawFrame{Raw: s, Func: m[1], Module: m[2], File: m[3], Line: stackAtoi(m[4])})
			continue
		}
		if m := reStackWin.FindStringSubmatch(s); m != nil && !reStackOops.MatchString(s) {
			set("windows")
			f := rawFrame{Raw: s, Module: m[1], Func: m[2], Offset: m[3]}
			if a := reStackWinSrc.FindStringSubmatch(s); a != nil {
				f.File, f.Line = a[1], stackAtoi(a[2])
			} else if a := reStackWinLine.FindStringSubmatch(s); a != nil {
				f.Line = stackAtoi(a[1])
			}
			frames = append(frames, f)
			continue
		}
		if m := reStackOops.FindStringSubmatch(s); m != nil {
			set("kernel")
			f := rawFrame{Raw: s, Func: m[2], Offset: m[3], Module: m[4], File: m[5], Line: stackAtoi(m[6]), Unreliable: m[1] != ""}
			if h := reStackOopsHead.FindStringSubmatch(s); h != nil {
				if !strings.EqualFold(h[1], "lr") {
					heads = append(heads, f)
				}
				continue
			}
			frames = append(frames, f)
			continue
		}
		if m := reStackDecoded.FindStringSubmatch(s); m != nil {
			set("kernel")
			frames = append(frames, rawFrame{Raw: s, Func: m[2], File: m[3], Line: stackAtoi(m[4]), Unreliable: m[1] != ""})
			continue
		}
	}
	if len(heads) > 0 {
		// 落ちた所の関数。Call Trace の頭が同じ関数なら重ねない
		h := heads[0]
		if len(frames) == 0 || cleanFrameName(frames[0].Func) != cleanFrameName(h.Func) {
			frames = append([]rawFrame{h}, frames...)
		}
	}
	if len(frames) == 0 {
		frames = parsePlainStack(lines)
		format = "names"
	}
	for i := range frames {
		frames[i].Func, frames[i].Clone = splitClone(cleanFrameName(frames[i].Func))
		frames[i].File = strings.ReplaceAll(frames[i].File, "\\", "/")
	}
	return frames, format
}

// parsePlainStack は名前の一覧（1 行に 1 つ、または空白・カンマ・矢印で区切ったもの）と、
// addr2line -f の「名前の行、場所の行」の繰り返しを読む。
func parsePlainStack(lines []string) []rawFrame {
	var out []rawFrame
	for _, ln := range lines {
		s := strings.TrimSpace(ln)
		if s == "" {
			continue
		}
		if m := reStackFileLine.FindStringSubmatch(s); m != nil {
			// 前の名前の場所（addr2line -f）。名前が無ければ場所だけのフレーム
			if n := len(out); n > 0 && out[n-1].File == "" && out[n-1].Func != "" {
				out[n-1].File, out[n-1].Line = m[1], stackAtoi(m[2])
			} else {
				out = append(out, rawFrame{Raw: s, File: m[1], Line: stackAtoi(m[2])})
			}
			continue
		}
		for _, w := range strings.FieldsFunc(s, func(r rune) bool {
			return r == ' ' || r == '\t' || r == ',' || r == '|'
		}) {
			w = strings.Trim(w, "<>-;")
			if w == "" || w == "at" || w == "in" || !reStackName.MatchString(w) {
				continue
			}
			out = append(out, rawFrame{Raw: w, Func: w})
		}
	}
	return out
}

// stripLogPrefix はログの行頭（カーネルの `[  12.345678] `、Valgrind の `==123== `、
// syslog の時刻とホスト）を落とす。
func stripLogPrefix(s string) string {
	t := strings.TrimLeft(s, " \t")
	if strings.HasPrefix(t, "[") {
		if i := strings.Index(t, "]"); i > 0 && isTimestamp(t[1:i]) {
			t = t[i+1:]
		}
	}
	if strings.HasPrefix(t, "==") {
		if i := strings.Index(t[2:], "=="); i >= 0 {
			t = t[i+4:]
		}
	}
	if i := strings.Index(t, "kernel: "); i >= 0 {
		t = t[i+len("kernel: "):]
		if strings.HasPrefix(t, "[") {
			if j := strings.Index(t, "]"); j > 0 && isTimestamp(t[1:j]) {
				t = t[j+1:]
			}
		}
	}
	return t
}

func isTimestamp(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

// sanModule は `(/bin/app+0x1234)` の形の括弧の中身からモジュールを取る。
func sanModule(paren string) (string, bool) {
	p := strings.TrimSuffix(strings.TrimSpace(paren), ")")
	i := strings.LastIndex(p, "+0x")
	if i <= 0 || strings.ContainsAny(p, " ,=") {
		return "", false
	}
	return p[:i], true
}

// cleanFrameName はフレームの名前から引数、テンプレート引数、@plt、ポインタの印を落とす。
// `??` などの名前の無いフレームは空にする。
func cleanFrameName(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "("); i > 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "@"); i > 0 {
		s = s[:i]
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), " const")
	// テンプレート引数（入れ子も）を落とす
	for {
		j := strings.LastIndex(s, "<")
		if j < 0 {
			break
		}
		k := strings.Index(s[j:], ">")
		if k < 0 {
			s = s[:j]
			break
		}
		s = s[:j] + s[j+k+1:]
	}
	s = strings.TrimLeft(s, "&*")
	if s == "" || strings.HasPrefix(s, "?") || strings.HasPrefix(s, "0x") {
		return ""
	}
	return s
}

// splitClone はコンパイラが付けた印（foo.isra.0）を名前から分ける。
func splitClone(s string) (name, clone string) {
	if m := reStackClone.FindStringSubmatch(s); m != nil {
		return m[1], strings.TrimPrefix(m[2], ".")
	}
	return s, ""
}

func stackAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
