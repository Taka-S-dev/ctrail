package cli

import (
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
)

// help.go は使い方の表示。`ctrail -h` はコマンドの一覧（まとまりごと、1 行ずつ）、
// `ctrail CMD -h` と `ctrail help CMD` はそのコマンドの使い方、例、自分のフラグと
// 共通のフラグを分けて stdout に出す。打ち間違いには「もしかして」を 1 行だけ出す。

// groups はコマンドの一覧のまとまり。不具合を追うときの入口（logsite、stack）を先に置く。
var groups = []struct {
	title string
	names []string
}{
	{"Start from a symptom", []string{"logsite", "message", "stack"}},
	{"Find", []string{"def", "sym", "search", "refs"}},
	{"Calls", []string{"callers", "callees", "path", "impact"}},
	{"Inside one function", []string{"context", "body", "locks", "raises", "exits"}},
	{"Files", []string{"symbols", "read", "ifdef"}},
	{"Types, macros and state", []string{"members", "typeof", "targets", "macro", "expand", "enum", "value", "states"}},
	{"Includes", []string{"includes", "includers"}},
	{"Whole tree", []string{"unused", "cycles", "hooks", "hubs", "structure"}},
	{"Setup and server", []string{"status", "index", "mcp", "version"}},
}

// examples は各コマンドの例（1 つずつ）。
var examples = map[string]string{
	"status":    "ctrail status --coverage",
	"index":     "ctrail index --update",
	"context":   "ctrail context heap_update",
	"def":       "ctrail def palloc --info",
	"sym":       "ctrail sym '^heap_.*insert' --kind func",
	"search":    "ctrail search \"could not read block\" --glob '*.c' --limit 20",
	"refs":      "ctrail refs MaxBackends --assign",
	"callers":   "ctrail callers LockBuffer --arg 2 --value BUFFER_LOCK_EXCLUSIVE",
	"callees":   "ctrail callees src/backend/access/heap/heapam.c:2160 --depth 2",
	"path":      "ctrail path exec_simple_query heap_insert",
	"impact":    "git diff | ctrail impact --diff -",
	"body":      "ctrail body ExecInterpExpr --containing EEOP_SCAN_FETCHSOME",
	"locks":     "ctrail locks heap_update",
	"raises":    "ctrail raises heap_insert --level ERROR",
	"exits":     "ctrail exits ssl3_read_bytes",
	"symbols":   "ctrail symbols src/backend/utils/mmgr/mcxt.c",
	"read":      "ctrail read src/backend/utils/mmgr/mcxt.c:1387-1400",
	"stack":     "ctrail stack < backtrace.txt",
	"message":   "ctrail message ERR_LOW_BATTERY",
	"logsite":   "ctrail logsite 'ERROR:  could not open file \"base/1/1259\": No such file or directory'",
	"ifdef":     "ctrail ifdef src/include/pg_config_manual.h:120",
	"states":    "ctrail states state --type SSL_STATEM",
	"members":   "ctrail members MemoryContextData --layout",
	"typeof":    "ctrail typeof src/backend/executor/execMain.c:300 estate->es_snapshot",
	"targets":   "ctrail targets ExecProcNode",
	"includes":  "ctrail includes src/backend/utils/mmgr/mcxt.c --depth 2",
	"includers": "ctrail includers src/include/utils/palloc.h --count",
	"macro":     "ctrail macro BLCKSZ MaxHeapTupleSize",
	"expand":    "ctrail expand 'TupleDescAttr(tupdesc, i)' --steps",
	"enum":      "ctrail enum NodeTag",
	"value":     "ctrail value 0x0400 --bits",
	"unused":    "ctrail unused src/backend/utils",
	"cycles":    "ctrail cycles --includes",
	"hooks":     "ctrail hooks src/backend/tcop",
	"hubs":      "ctrail hubs src/backend/storage --limit 10",
	"structure": "ctrail structure src/backend --build",
	"mcp":       "ctrail mcp --root /path/to/tree",
	"version":   "ctrail version",
}

// shorts はコマンドの一覧に出す 1 行の説明（使い方の説明は表の summary）。
var shorts = map[string]string{
	"message":   "a message ID or error constant: its text, value and uses",
	"logsite":   "source lines that print a pasted log line or error message",
	"stack":     "a pasted backtrace to each frame's definition, hops checked",
	"def":       "where NAME is defined (gtags -> ctags -> rg)",
	"sym":       "symbols whose name matches a regex",
	"search":    "text search, with the function around each hit",
	"refs":      "every use of NAME (writes, reads, members), not only calls",
	"callers":   "who calls NAME, walking up",
	"callees":   "what a function or a range of lines calls",
	"path":      "one call path from FROM down to TO",
	"impact":    "what a change to NAME (or a whole diff) can reach",
	"context":   "one function in one answer: body, calls, callers, types",
	"body":      "the body of a function (or some switch cases)",
	"locks":     "locks taken, held at each call, and left held",
	"raises":    "error and abort sites reachable from a function",
	"exits":     "returns and gotos with their cleanup, and leaked acquires",
	"symbols":   "outline of a file: its functions with their lines",
	"read":      "part of a file (SJIS / EUC-JP decoded)",
	"ifdef":     "the #if / #ifdef blocks around a line",
	"members":   "members of a struct or union (--layout: offsets)",
	"typeof":    "the struct type of a variable or member chain at a line",
	"targets":   "functions a call through a function pointer can reach",
	"macro":     "integer value of #define macros",
	"expand":    "macro expansion of an expression or a line",
	"enum":      "members of an enum with their values",
	"value":     "which enum members and #defines equal N",
	"states":    "a state variable as a transition table",
	"includes":  "the files FILE #includes",
	"includers": "the files that #include FILE, up to the sources reached",
	"unused":    "functions with no use seen (dead code candidates)",
	"cycles":    "recursion or #include cycles",
	"hooks":     "function-pointer variables with their calls and sets",
	"hubs":      "most-called functions or most-included headers",
	"structure": "which parts of the tree use which",
	"status":    "index state, tools found, and what to do next",
	"index":     "build or update the gtags and ctags indexes",
	"mcp":       "serve the same questions as MCP tools over stdio",
	"version":   "print the version",
}

// globalFlags はどのコマンドにもある共通のフラグ。コマンドの使い方では別に並べる。
var globalFlags = map[string]bool{"root": true, "json": true, "max-chars": true}

// profileFlagNames はビルドの設定のフラグ。コマンドの使い方では別に並べる。
var profileFlagNames = map[string]bool{"define": true, "undef": true, "config": true, "no-profile": true, "only-built": true}

// placeholders はフラグの値の置き場の名前。
var placeholders = map[string]string{
	"dir": "DIR", "file": "FILE", "glob": "GLOB", "at": "FILE:LINE", "kind": "KIND", "path": "TEXT",
	"filter": "TEXT", "group": "BY", "type": "TYPE", "receiver": "EXPR", "value": "V", "format": "FORMAT",
	"diff": "FILE", "level": "L[,L]", "pair": "ACQ:REL", "prefix": "P", "use": "NAME=FILE[:LINE]", "keep": "NAME[,NAME]",
	"define": "NAME[=V]", "undef": "NAME", "config": "FILE", "enc": "ENC", "containing": "TEXT", "abi": "ABI",
	"order": "ORDER", "from": "A", "to": "B", "since": "MS", "root": "DIR",
}

// usage はコマンドの一覧を出す。
func usage(w io.Writer) {
	fmt.Fprintln(w, "ctrail: read C/C++ code through gtags, ctags and ripgrep")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "usage: ctrail [--root DIR] [--json] [--max-chars N] COMMAND [ARGS]")
	byName := map[string]command{}
	for _, c := range commands {
		byName[c.name] = c
	}
	for _, g := range groups {
		fmt.Fprintf(w, "\n%s:\n", g.title)
		for _, n := range g.names {
			short := shorts[n]
			if short == "" {
				short = shortSummary(byName[n].summary)
			}
			fmt.Fprintf(w, "  %-10s %s\n", n, short)
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "`ctrail help COMMAND` (or `ctrail COMMAND -h`) shows a command's arguments, flags and an example.")
	fmt.Fprintln(w, "Paths in the output are relative to the root; pass them back as they are.")
	fmt.Fprintln(w, "Text starting with -> is taken as an argument (search \"->next\"); put -- before other text starting with -.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "environment:")
	fmt.Fprintln(w, "  CTRAIL_ROOT             the root when --root is not given")
	fmt.Fprintln(w, "  CTRAIL_MAX_CHARS        the default of --max-chars (0 = no limit, else at least 300)")
	fmt.Fprintln(w, "  CTRAIL_PROGRESS_WINDOW  0 (or off, false, no): never open the index progress window")
	fmt.Fprintln(w, "  CTRAIL_CTAGS            the ctags program to use (default: Universal Ctags found on PATH or in scoop)")
	fmt.Fprintln(w, "  CTRAIL_DEBUG            any value: log the engine's steps to stderr")
}

// shortSummary は一覧に出す短い説明（最初の区切りまで、80 桁に収まる長さ）。
func shortSummary(s string) string {
	for _, sep := range []string{"; ", " (", ": "} {
		if i := strings.Index(s, sep); i > 20 {
			s = s[:i]
		}
	}
	const max = 66
	if r := []rune(s); len(r) > max {
		s = strings.TrimRight(string(r[:max-3]), " ,") + "..."
	}
	return s
}

// commandHelp はコマンド 1 つの使い方。
func commandHelp(w io.Writer, cmd *command, fs *flag.FlagSet) {
	fmt.Fprintf(w, "usage: ctrail %s %s\n", cmd.name, cmd.args)
	fmt.Fprintf(w, "  %s\n", cmd.summary)
	if ex := examples[cmd.name]; ex != "" {
		fmt.Fprintf(w, "\nexample:\n  %s\n", ex)
	}
	var own, prof, glob []*flag.Flag
	fs.VisitAll(func(f *flag.Flag) {
		switch {
		case globalFlags[f.Name]:
			glob = append(glob, f)
		case profileFlagNames[f.Name]:
			prof = append(prof, f)
		default:
			own = append(own, f)
		}
	})
	section := func(title string, fl []*flag.Flag, defaults bool) {
		if len(fl) == 0 {
			return
		}
		sort.Slice(fl, func(i, j int) bool { return fl[i].Name < fl[j].Name })
		fmt.Fprintf(w, "\n%s:\n", title)
		for _, f := range fl {
			name := "--" + f.Name
			if p := placeholder(f); p != "" {
				name += " " + p
			}
			text := f.Usage
			if defaults && !isZeroDefault(f) {
				text += fmt.Sprintf(" (default %s)", f.DefValue)
			}
			if len(name) <= 20 {
				fmt.Fprintf(w, "  %-20s  %s\n", name, text)
			} else {
				fmt.Fprintf(w, "  %s\n  %-20s  %s\n", name, "", text)
			}
		}
	}
	section("flags", own, true)
	section("build profile flags", prof, true)
	// 共通のフラグの既定は、コマンドの前に打った値ではなく本来の既定を言う（値は説明に書いてある）
	section("global flags (also before the command)", glob, false)
}

// placeholder はフラグの値の置き場の名前（真偽のフラグは無し）。
func placeholder(f *flag.Flag) string {
	if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
		return ""
	}
	// body の --at は行番号の並び（def の --at は FILE:LINE）
	if f.Name == "at" && strings.Contains(f.Usage, "lines (comma-separated)") {
		return "L[,L]"
	}
	if p, ok := placeholders[f.Name]; ok {
		return p
	}
	if g, ok := f.Value.(flag.Getter); ok {
		switch g.Get().(type) {
		case int, int64, uint, uint64:
			return "N"
		}
	}
	return "VALUE"
}

func isZeroDefault(f *flag.Flag) bool {
	switch f.DefValue {
	case "", "0", "false", "[]":
		return true
	}
	return false
}

// unknownFlagMessage は知らないフラグの短い知らせ（使い方を全部は出さない）。
func unknownFlagMessage(err error, fs *flag.FlagSet, cmd string) string {
	msg := err.Error()
	const pre = "flag provided but not defined: -"
	if strings.HasPrefix(msg, pre) {
		name := strings.TrimPrefix(msg, pre)
		var names []string
		fs.VisitAll(func(f *flag.Flag) { names = append(names, f.Name) })
		msg = "unknown flag --" + name
		if s := closest(name, names); s != "" {
			msg += " (did you mean --" + s + "?)"
		}
	} else {
		// flag パッケージの言い方の -name を --name に揃える
		msg = strings.Replace(msg, " -", " --", 1)
	}
	return "error: " + msg + "\nrun `ctrail " + cmd + " -h` for its flags"
}

// unknownCommandMessage は知らないコマンドの短い知らせ。
func unknownCommandMessage(name string) string {
	var names []string
	for _, c := range commands {
		names = append(names, c.name)
	}
	msg := fmt.Sprintf("unknown command %q", name)
	if s := closest(name, names); s != "" {
		msg += " (did you mean " + s + "?)"
	}
	return "error: " + msg + "\nrun `ctrail -h` for the list of commands"
}
