package engine

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// extraScenarioCases は場面の問いのうち、scenario_test.go の外で書くもの（問いの名前 → 答え）。
//
//	// want stack F... = callee<caller:how   フレーム（内側から）の組ごとの確かめ
//	// want stack-def F... = name:file:line  フレームごとに選んだ定義（無ければ name:none、
//	                                         決まらなければ name:?）
//	// want stack-order F... = innermost-first  名前だけの一覧を読んだ向き
//	// want stack-line F... = name:ok           フレームの行の確かめ（ok / other / outside）
//	// want stack-next F... = name               読み始めるとよいフレーム（next: の行）
//
// F は NAME か NAME@FILE[:LINE]（gdb の `#N NAME () at FILE:LINE` の形にして渡す）。
var extraScenarioCases = map[string]func(*Engine, scenarioCase) (string, error){
	"stack":       runStackCase,
	"stack-def":   runStackCase,
	"stack-order": runStackCase,
	"stack-line":  runStackCase,
	"stack-next":  runStackCase,
}

func runStackCase(e *Engine, c scenarioCase) (string, error) {
	text, plain := stackCaseText(c.args)
	o := StackOptions{Text: text}
	if !plain {
		o.Order = "inner"
	}
	r, err := e.Stack(context.Background(), o)
	if err != nil {
		return "", err
	}
	var out []string
	switch c.query {
	case "stack":
		for _, l := range r.Links {
			out = append(out, r.Frames[l.Callee].Func+"<"+r.Frames[l.Caller].Func+":"+l.How)
		}
	case "stack-def":
		for _, f := range r.Frames {
			switch {
			case f.Def != nil:
				out = append(out, f.Func+":"+f.Def.File+":"+strconv.Itoa(f.Def.Line))
			case f.Pick == "ambiguous":
				out = append(out, f.Func+":?")
			default:
				out = append(out, f.Func+":none")
			}
		}
	case "stack-order":
		return r.Order, nil
	case "stack-next":
		if r.Next < 0 {
			return "none", nil
		}
		return r.Frames[r.Next].Func, nil
	case "stack-line":
		for _, f := range r.Frames {
			if f.LineCheck != "" {
				out = append(out, f.Func+":"+f.LineCheck)
			}
		}
	}
	return setString(out), nil
}

// stackCaseText は場面のフレームの書き方をバックトレースの文にする。どれにも場所が
// 無ければ名前だけの一覧（向きを読ませる）。
func stackCaseText(args []string) (string, bool) {
	plain := true
	var b strings.Builder
	for i, a := range args {
		name, at, ok := strings.Cut(a, "@")
		if !ok {
			b.WriteString("#" + strconv.Itoa(i) + "  0x0000 in " + name + " ()\n")
			continue
		}
		plain = false
		if !strings.Contains(at, ":") {
			at += ":0"
		}
		b.WriteString("#" + strconv.Itoa(i) + "  0x0000 in " + name + " (x=1) at " + at + "\n")
	}
	if plain {
		return strings.Join(args, "\n"), true
	}
	return b.String(), false
}

// 貼られる形ごとに、フレームの名前・場所・印を読めるか
func TestParseStack(t *testing.T) {
	cases := []struct {
		name, text, format string
		want               []string // name|file|line|module|flags
	}{
		{"gdb", `#0  0x00007f1c in __GI_raise (sig=sig@entry=6) at ../sysdeps/unix/sysv/linux/raise.c:50
#1  heap_insert (relation=0x7f, tup=0x55 "a (b)", cid=0) at heapam.c:2100
#2  0x000055d1 in ExecProcNode (node=0x55) at ../../../src/include/executor/executor.h:273
#3  0x00007f in __libc_start_main () from /lib/x86_64-linux-gnu/libc.so.6
#4  0x0000 in ?? ()`, "gdb", []string{
			"__GI_raise|../sysdeps/unix/sysv/linux/raise.c|50||",
			"heap_insert|heapam.c|2100||",
			"ExecProcNode|../../../src/include/executor/executor.h|273||",
			"__libc_start_main||0|/lib/x86_64-linux-gnu/libc.so.6|",
			"||0||",
		}},
		{"sanitizer", `==1234==ERROR: AddressSanitizer: heap-use-after-free on address 0x602
READ of size 4 at 0x602 thread T0
    #0 0x4f8b2e in parse_header /src/app/net/rx.c:123:5
    #1 0x4f9000 in rx_loop /src/app/net/rx.c:300
    #2 0x7f12 in __libc_start_main (/lib/x86_64-linux-gnu/libc.so.6+0x21b96)`, "sanitizer", []string{
			"parse_header|/src/app/net/rx.c|123||",
			"rx_loop|/src/app/net/rx.c|300||",
			"__libc_start_main||0|/lib/x86_64-linux-gnu/libc.so.6|",
		}},
		{"valgrind", `==12== Invalid read of size 4
==12==    at 0x4005E4: foo (x.c:12)
==12==    by 0x400601: main (main.c:30)
==12==    by 0x4E5: (below main) (in /lib/libc.so)`, "valgrind", []string{
			"foo|x.c|12||",
			"main|main.c|30||",
		}},
		{"oops", `[  12.3] RIP: 0010:ext4_da_write_begin+0x1a/0x300
[  12.4] Call Trace:
[  12.4]  <TASK>
[  12.4]  ? __die+0x23/0x70
[  12.4]  generic_perform_write.isra.0+0x10c/0x2a0
[  12.4]  ext4_file_write_iter+0x5b/0x7e0 [ext4]
[  12.4]  [<ffffffff8105a2a1>] vfs_write+0x2a1/0x3d0
[  12.4]  </TASK>`, "kernel", []string{
			"ext4_da_write_begin||0||",
			"__die||0||?",
			"generic_perform_write||0||isra.0",
			"ext4_file_write_iter||0|ext4|",
			"vfs_write||0||",
		}},
		{"oops-same-head", `pc : foo+0x10/0x20
lr : bar+0x30/0x40
Call trace:
 foo+0x10/0x20
 bar+0x30/0x40`, "kernel", []string{"foo||0||", "bar||0||"}},
		{"oops-decoded", ` ext4_file_write_iter (fs/ext4/file.c:719) ext4
 vfs_write+0x2a1/0x3d0 fs/read_write.c:588`, "kernel", []string{
			"ext4_file_write_iter|fs/ext4/file.c|719||",
			"vfs_write|fs/read_write.c|588||",
		}},
		{"windbg", `00 0012fe8c 00401234 app!parse_header+0x12 [c:\src\net\rx.c @ 123]
01 0012fe9c 00401300 app!rx_loop+0x40
02 0012feac 7c817077 kernel32!BaseProcessStart+0x23`, "windows", []string{
			"parse_header|c:/src/net/rx.c|123|app|",
			"rx_loop||0|app|",
			"BaseProcessStart||0|kernel32|",
		}},
		{"visual-studio", `>	app.exe!parse_header(int len=4) Line 123	C
 	app.exe!Net::Rx::loop() Line 300	C++`, "windows", []string{
			"parse_header||123|app.exe|",
			"Net::Rx::loop||300|app.exe|",
		}},
		{"addr2line", `parse_header
/src/app/net/rx.c:123
rx_loop
/src/app/net/rx.c:300 (discriminator 2)`, "names", []string{
			"parse_header|/src/app/net/rx.c|123||",
			"rx_loop|/src/app/net/rx.c|300||",
		}},
		{"names", "leaf, mid <- top()", "names", []string{"leaf||0||", "mid||0||", "top||0||"}},
		{"cpp", `#0  0x1 in ns::Klass<int>::run(int) const (this=0x1) at k.cpp:10`, "gdb", []string{"ns::Klass::run|k.cpp|10||"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs, format := parseStack(c.text)
			if format != c.format {
				t.Errorf("format = %q, want %q", format, c.format)
			}
			var got []string
			for _, f := range fs {
				flags := f.Clone
				if f.Unreliable {
					flags += "?"
				}
				got = append(got, f.Func+"|"+f.File+"|"+strconv.Itoa(f.Line)+"|"+f.Module+"|"+flags)
			}
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
		})
	}
}
