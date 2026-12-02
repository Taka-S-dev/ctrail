// Package cli is the command line: one subcommand per question.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/render"
)

// Version は `ctrail version` が出す版。ビルド時に -ldflags で上書きできる。
var Version = "0.1.0"

// MCPServe は `ctrail mcp` の本体。循環 import を避けるため main から渡す。
var MCPServe func(ctx context.Context, root string) error

type command struct {
	name    string
	args    string
	summary string
	run     func(ctx context.Context, c *call) error
}

// call は1回の呼び出しの文脈。
type call struct {
	name     string // コマンドの名前
	fs       *flag.FlagSet
	pos      []string
	root     *string
	asJSON   *bool
	maxChars *int
	// maxSet は上限を利用者が決めたこと（--max-chars か CTRAIL_MAX_CHARS。0 も含む）。
	// implicitMax は、決めていないので、出力先がパイプのときの既定の上限を使っていること
	maxSet      bool
	implicitMax bool
	out         io.Writer
	eng         *engine.Engine
	// warned は索引が古いことの注意を、もう答えの中に書いたこと
	warned bool
}

func (c *call) engine() (*engine.Engine, error) {
	if c.eng != nil {
		return c.eng, nil
	}
	root := *c.root
	if root == "" {
		root = os.Getenv("CTRAIL_ROOT")
	}
	if root == "" {
		wd, _ := os.Getwd()
		root = engine.FindRoot(wd)
	}
	e, err := engine.New(root)
	if err != nil {
		return nil, err
	}
	c.eng = e
	return e, nil
}

// emit は結果を JSON か文章で出す。
func (c *call) emit(v any, text func() string) error {
	if *c.asJSON {
		// JSON は読むプログラムのためのものなので、上限を利用者が決めたときだけ切る
		// （パイプの既定の上限では切らない）。切ったら答えの "output_cut" と stderr で言う
		max := 0
		if !c.implicitMax {
			max = *c.maxChars
		}
		w := c.indexWarning(v)
		if w != "" && max > 0 {
			max -= utf8.RuneCountInString(w) + 20
		}
		out, note, err := render.FitJSON(v, max, true)
		if err != nil {
			return err
		}
		// 注意は JSON の本体にも "warnings" で入れる（オブジェクトのときだけ。配列の答えは
		// 形を変えない）。stderr にも今までどおり出す
		if w != "" {
			out, _ = render.AddJSONWarnings(out, []string{w})
		}
		if note != "" {
			fmt.Fprintln(c.fs.Output(), "ctrail: "+note)
		}
		_, err = c.out.Write(out)
		return err
	}
	w := c.indexWarning(v)
	c.warned = c.warned || w != ""
	t := text()
	out := fitWithWarning(t, w, *c.maxChars, c.cutAdvice())
	if c.implicitMax && utf8.RuneCountInString(out) < utf8.RuneCountInString(t) {
		c.noteImplicitCut()
	}
	_, err := io.WriteString(c.out, out)
	return err
}

// clampNote は、利用者が渡した --NAME の値が上限を超えていて、コマンドが used に下げたことを
// stderr に言う（答えの見出しの数だけでは、黙って変えられたことに気づかない）。
func (c *call) clampNote(name string, used int) {
	f := c.fs.Lookup(name)
	if f == nil {
		return
	}
	given := false
	c.fs.Visit(func(v *flag.Flag) { given = given || v.Name == name })
	asked, err := strconv.Atoi(f.Value.String())
	if !given || err != nil || used <= 0 || asked <= used {
		return
	}
	fmt.Fprintf(c.fs.Output(), "ctrail: --%s %d is over the most this command takes; used %d\n", name, asked, used)
}

// PipeMaxChars は、出力先がパイプで、上限を決めていないときの文章の答えの上限。エージェントは
// シェルからパイプで呼び、長い答えは途中で捨てられるか、ファイルに逃がされて読み直される
// （MCP の既定と同じ値）。端末とファイルへの出力は切らない。JSON とグラフも切らない。
const PipeMaxChars = 24000

// noteImplicitCut は、パイプの既定の上限で切ったことを stderr に言う（grep などに渡して、
// 答えの中の知らせの行が落ちても、切られたことが分かるように）。
func (c *call) noteImplicitCut() {
	fmt.Fprintf(c.fs.Output(), "ctrail: output cut at %d characters (the default when stdout is a pipe); --max-chars 0 or CTRAIL_MAX_CHARS=0 prints all\n", *c.maxChars)
}

// cutAdvice は、答えを切ったときに勧める絞り方。このコマンドに本当にあるフラグだけを言う。
func (c *call) cutAdvice() string {
	var fl []string
	for _, f := range []string{"dir", "glob", "file", "filter", "limit", "depth", "top"} {
		ff := c.fs.Lookup(f)
		if ff == nil {
			continue
		}
		if f == "depth" && ff.Value.String() == "1" {
			continue // もう 1 段だけ
		}
		fl = append(fl, "--"+f)
	}
	if c.fs.Lookup("group") != nil {
		fl = append(fl, "--group (counts only)")
	}
	s := "narrow the question"
	switch len(fl) {
	case 0:
	case 1:
		s = "narrow with " + fl[0]
	default:
		s = "narrow with " + strings.Join(fl[:len(fl)-1], ", ") + " or " + fl[len(fl)-1]
	}
	if c.implicitMax {
		s += "; --max-chars 0 prints all"
	}
	return s
}

// indexWarning は、このコマンドの答えが索引に頼り、索引が古いときの注意（まだ出していなければ）。
// 答え v に出たファイルが索引の後に変わっていれば、そのファイルを名前で言う。
func (c *call) indexWarning(v any) string {
	if !usesIndex[c.name] || c.eng == nil || c.warned {
		return ""
	}
	return c.eng.AnswerWarning(v)
}

// fitWithWarning は、索引が古いことの注意 w を答えの終わりの行にしてから max に収める。
// Fit は終わりの warning: の行を残して本文を切るので、注意も --max-chars の内に数える
// （後から足すと、上限を超えて出してしまう）。
func fitWithWarning(t, w string, max int, advice string) string {
	if w != "" {
		t = strings.TrimRight(t, "\n") + "\n" + w + "\n"
	}
	return render.FitAdvice(t, max, advice)
}

func (c *call) need(n int, usage string) error {
	if len(c.pos) < n {
		return usageError(usage)
	}
	return nil
}

type usageError string

func (u usageError) Error() string { return "usage: ctrail " + string(u) }

// flagError はフラグの読み違い。flag パッケージがもう誤りと使い方を出しているので、
// Main は何も足さずに使い方の誤り（2）で終わる。
type flagError struct{ err error }

func (f flagError) Error() string { return f.err.Error() }

var commands []command

// usesIndex は答えが gtags の索引に頼るコマンド。索引が古ければ注意を添える。
var usesIndex = map[string]bool{
	"def": true, "refs": true, "callers": true, "callees": true,
	"path": true, "impact": true, "body": true, "states": true,
	"members": true, "typeof": true, "targets": true, "macro": true, "expand": true, "context": true,
	"enum": true, "value": true, "raises": true, "exits": true, "stack": true,
}

func init() {
	commands = []command{
		{"status", "[--coverage]", "index state (fresh or stale), tools found, and what to do next", cmdStatus},
		{"index", "[--update] [--gtags|--ctags]", "build or update the gtags and ctags indexes", cmdIndex},
		{"context", "NAME|FILE:LINE | NAME NAME...", "one function in one answer: signature, comment, body (long ones trimmed), calls, pointer targets, callers, types; with several names, each of them plus the call paths linking them", cmdContext},
		{"def", "NAME... [--file F] [--dir D] [--at FILE:LINE] [--info]", "where NAME is defined (gtags -> ctags -> rg), with its signature and comment on --info", cmdDef},
		{"sym", "PATTERN [--kind K] [--case] [--limit N] [--path P]", "find symbols whose NAME matches a regex", cmdSym},
		{"search", "PATTERN [--regex] [--word] [--case] [--glob G] [--dir D] [--context N] [--limit N] [--offset N] [--enc E] [--group func|file|dir] [--files]", "text search, with the enclosing function of each hit (--group: counts per function, file or directory)", cmdSearch},
		{"refs", "NAME [--assign|--read] [--filter F] [--group value|func|file[,..]] [--dir D] [--limit N]", "every use of NAME, not only calls", cmdRefs},
		{"callers", "NAME [--depth N] [--dir D] [--glob G] [--arg N] [--held] [--group func|file|dir] [--format dot|mermaid]", "who calls NAME, walking up (and what each passes as argument N, or which locks it holds; --group: counts per function, file or directory)", cmdCallers},
		{"callees", "NAME|FILE:LINE|FILE:START-END [--depth N] [--all] [--preview N] [--format dot|mermaid]", "what a function (or a range of lines) calls, with each definition and how sure it is", cmdCallees},
		{"path", "FROM TO [--depth N] [--dir D] [--format dot|mermaid]", "one call path from FROM down to TO (path F F: a loop back to F, i.e. recursion)", cmdPath},
		{"impact", "NAME|--diff FILE [--signature] [--depth N] [--dir D] [--limit N] [--format dot|mermaid]", "what a change to NAME (or a whole diff) can reach, level by level", cmdImpact},
		{"body", "NAME|FILE:LINE [--at L,L] [--containing W]", "the body of a function (or just some switch cases)", cmdBody},
		{"locks", "NAME|FILE:LINE", "the locks a function takes and releases, which are held at each call, and paths that return with one still held", cmdLocks},
		{"raises", "NAME|FILE:LINE [--depth N] [--level L[,L]]", "the error and abort sites reachable from a function (ereport ERROR, BUG_ON, ERR_raise, abort), by level, with the call chain", cmdRaises},
		{"exits", "NAME|FILE:LINE [--pair ACQ:REL[,..]]", "every return and goto of a function with its condition, the cleanup under each label, and acquires a path may not release", cmdExits},
		{"symbols", "FILE", "outline of a file: its functions with their lines", cmdSymbols},
		{"read", "FILE[:START[-END]]", "read part of a file (SJIS / EUC-JP decoded)", cmdRead},
		{"stack", "[TEXT|NAME...] [--order inner|outer]", "from a pasted backtrace (gdb, sanitizer, Valgrind, kernel oops, WinDbg/Visual Studio, addr2line, or names; stdin when no TEXT) to each frame's definition, checking that each frame calls the next", cmdStack},
		{"logsite", "\"TEXT\" [--dir D] [--limit N]", "from a pasted log line, error message or format string to the source lines that print it", cmdLogsite},
		{"ifdef", "FILE:LINE", "the #if / #ifdef blocks around a line", cmdIfdef},
		{"states", "VAR [--dir D] [--glob G] [--type T] [--format dot|mermaid]", "a state variable as a transition table", cmdStates},
		{"members", "TYPE [--layout [--abi lp64|ilp32|llp64]]", "the members of a struct or union in declaration order (typedefs followed): #if conditions, bit widths, array sizes, nested bodies; --layout estimates offsets", cmdMembers},
		{"typeof", "FILE:LINE EXPR", "the struct type of a variable or member chain (s->method) at a line", cmdTypeOf},
		{"targets", "MEMBER|FILE:LINE [MEMBER] [--type T] [--dir D]", "which functions a call through a function-pointer member or variable can reach", cmdTargets},
		{"includes", "FILE [--depth N] [--format dot|mermaid]", "the files FILE #includes, resolved inside the tree", cmdIncludes(false)},
		{"includers", "FILE [--depth N] [--sources] [--dir D] [--count] [--format dot|mermaid]", "the files that #include FILE, up to the source files a header change reaches", cmdIncludes(true)},
		{"macro", "NAME... | --expand EXPR|FILE:LINE", "the integer value of #define macros, with the macros it went through (--expand: expand an expression)", cmdMacro},
		{"expand", "EXPR|FILE:LINE [--steps] [--use NAME=FILE[:LINE]]", "expand the macros of an expression or of the statement at a line, as the preprocessor would", cmdExpand},
		{"enum", "TYPE|MEMBER", "the members of an enum with their values, #if conditions and comments", cmdEnum},
		{"value", "N [--prefix P] [--limit N]", "which enum members and #defines equal N (decimal, 0x hex or negative)", cmdValue},
		{"unused", "[DIR|FILE] [--global]", "static functions with no use seen in their file (dead code candidates; maybe rows may still be used); --global: non-static ones with no use seen in the tree", cmdUnused},
		{"cycles", "[DIR|FILE] [--includes] [--format dot|mermaid]", "recursion (functions calling themselves or each other) or #include cycles, with the lines", cmdCycles},
		{"hooks", "[DIR|FILE]", "function-pointer variables (hooks) declared there, with every call through them and every place they are set or saved", cmdHooks},
		{"hubs", "[DIR|FILE] [--headers] [--top N]", "the functions with the most callers and callees, or the headers most source files include", cmdHubs},
		{"structure", "[FOCUS] [--top N] [--build] [--depth N] [--files] [--from A --to B]", "which parts of the tree use which (from the gtags index); --from/--to: the symbols of one edge", cmdStructure},
		{"mcp", "", "serve the same questions as MCP tools over stdio", cmdMCP},
		{"version", "", "print the version", func(_ context.Context, c *call) error {
			_, err := fmt.Fprintln(c.out, "ctrail", Version)
			return err
		}},
	}
}

// Main は引数を読んでコマンドを実行し、終了コードを返す。
func Main(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	globalRoot, globalJSON := "", false
	envMax, maxSet := os.LookupEnv("CTRAIL_MAX_CHARS")
	globalMax, _ := strconv.Atoi(envMax)
	// コマンド名より前の --root / --json / --max-chars も受け付ける
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		a := args[0]
		maxArg := ""
		switch {
		case (a == "--max-chars" || a == "-max-chars") && len(args) > 1:
			maxArg = args[1]
			args = args[2:]
		case strings.HasPrefix(a, "--max-chars=") || strings.HasPrefix(a, "-max-chars="):
			maxArg = a[strings.Index(a, "=")+1:]
			args = args[1:]
		}
		if maxArg != "" {
			n, err := strconv.Atoi(maxArg)
			if err != nil {
				fmt.Fprintf(stderr, "--max-chars takes a number, not %q\n", maxArg)
				return 2
			}
			globalMax, maxSet = n, true
			continue
		}
		switch {
		case a == "--json" || a == "-json":
			globalJSON = true
			args = args[1:]
		case (a == "--root" || a == "-root") && len(args) > 1:
			globalRoot = args[1]
			args = args[2:]
		case strings.HasPrefix(a, "--root="):
			globalRoot = strings.TrimPrefix(a, "--root=")
			args = args[1:]
		case a == "-h" || a == "--help" || a == "-help":
			usage(stdout)
			return 0
		default:
			fmt.Fprintf(stderr, "unknown option %s\n", a)
			usage(stderr)
			return 2
		}
	}
	if len(args) == 0 {
		usage(stdout)
		return 0
	}
	name := args[0]
	if name == "help" {
		usage(stdout)
		return 0
	}
	var cmd *command
	for i := range commands {
		if commands[i].name == name {
			cmd = &commands[i]
		}
	}
	if cmd == nil {
		fmt.Fprintf(stderr, "unknown command %q\n\n", name)
		usage(stderr)
		return 2
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	c := &call{name: name, fs: fs, out: stdout, maxSet: maxSet}
	c.root = fs.String("root", globalRoot, "source tree root (default: nearest folder with GTAGS, tags or .ctrail, else with .git)")
	c.asJSON = fs.Bool("json", globalJSON, "print JSON instead of text")
	c.maxChars = fs.Int("max-chars", globalMax, "cut the answer to this many characters, keeping the hint lines (0 = no limit, else at least 300; default from CTRAIL_MAX_CHARS, else 24000 for a text answer when stdout is a pipe)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: ctrail %s %s\n  %s\n\nflags:\n", cmd.name, cmd.args, cmd.summary)
		fs.PrintDefaults()
	}
	// 各コマンドのフラグは run の中で足すので、先に定義だけを済ませる
	c.pos = args[1:]
	if err := cmd.run(ctx, c); err != nil {
		var u usageError
		switch {
		case errors.Is(err, flag.ErrHelp):
			return 0
		case errors.As(err, &u):
			fmt.Fprintln(stderr, u.Error())
			return 2
		case errors.As(err, new(flagError)):
			return 2
		default:
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
	}
	if usesIndex[name] && c.eng != nil && !c.warned {
		if w := c.eng.StaleWarning(); w != "" {
			// JSON は1つの値のまま読めるよう、注意は stderr に出す
			to := stdout
			if *c.asJSON {
				to = stderr
			}
			fmt.Fprintln(to, w)
		}
	}
	return 0
}

// parse はフラグと位置引数を読む。フラグは位置引数の後ろに置いてもよい。
//
// `--` の後ろは全部が位置引数（`search -- -a -b`）。`->next` のように `->` で始まる語は
// フラグではなく位置引数として読む（C のメンバーの矢印を探すことが多い）。ただし値を取る
// フラグの直後なら、そのフラグの値。
func (c *call) parse() error {
	rest := c.pos
	var pos []string
	for len(rest) > 0 {
		// 先頭が `->` で始まる語なら、フラグの読み取りに渡さずに位置引数にする
		if strings.HasPrefix(rest[0], "->") {
			pos = append(pos, rest[0])
			rest = rest[1:]
			continue
		}
		// 途中の `->` の語（前が値を取るフラグでないもの）までを先に読む
		cut := len(rest)
		for i := 1; i < len(rest); i++ {
			if strings.HasPrefix(rest[i], "->") && !c.takesValue(rest[i-1]) {
				cut = i
				break
			}
			if rest[i-1] == "--" {
				break
			}
		}
		before := len(rest[:cut])
		if err := c.fs.Parse(rest[:cut]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return err
			}
			return flagError{err}
		}
		left := c.fs.Args()
		consumed := before - len(left)
		if consumed > 0 && rest[consumed-1] == "--" {
			pos = append(pos, left...)
			pos = append(pos, rest[cut:]...)
			break
		}
		if len(left) > 0 {
			pos = append(pos, left[0])
			rest = append(append([]string(nil), left[1:]...), rest[cut:]...)
			continue
		}
		rest = rest[cut:]
	}
	c.pos = pos
	// 小さすぎる上限では、切った知らせも索引の注意も入らない。黙って超えるか黙って
	// 落とすかになるので、使い方の誤りにする
	if c.maxChars != nil {
		if err := render.CheckMaxChars(*c.maxChars); err != nil {
			fmt.Fprintln(c.fs.Output(), err)
			return flagError{err}
		}
		c.fs.Visit(func(f *flag.Flag) {
			if f.Name == "max-chars" {
				c.maxSet = true
			}
		})
		if !c.maxSet && *c.maxChars == 0 && isPipe(c.out) {
			*c.maxChars, c.implicitMax = PipeMaxChars, true
		}
	}
	return nil
}

// takesValue は arg が、値を次の語で取るフラグ（`--filter X`）か。
func (c *call) takesValue(arg string) bool {
	if !strings.HasPrefix(arg, "-") || strings.Contains(arg, "=") {
		return false
	}
	f := c.fs.Lookup(strings.TrimLeft(arg, "-"))
	if f == nil {
		return false
	}
	if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
		return false
	}
	return true
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "ctrail: read C/C++ code through gtags, ctags and ripgrep")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "usage: ctrail [--root DIR] [--json] COMMAND [ARGS]")
	fmt.Fprintln(w, "")
	for _, c := range commands {
		fmt.Fprintf(w, "  %-10s %s\n", c.name, c.summary)
	}
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Paths in the output are relative to the root; pass them back as they are.")
	fmt.Fprintln(w, "`ctrail COMMAND -h` shows the flags of one command.")
	fmt.Fprintln(w, "Text starting with -> is taken as an argument (search \"->next\"); put -- before other text starting with -.")
}

// reLoc は FILE:LINE（Windows のドライブ文字を含むパスでも、最後の :数字 で切る）。
var reLoc = regexp.MustCompile(`^(.+):(\d+)(?:-(\d+))?$`)

// splitLoc は "FILE:LINE" または "FILE:START-END" を分ける。行が無ければ 0。
func splitLoc(s string) (file string, start, end int) {
	m := reLoc.FindStringSubmatch(s)
	if m == nil {
		return s, 0, 0
	}
	start, _ = strconv.Atoi(m[2])
	if m[3] != "" {
		end, _ = strconv.Atoi(m[3])
	}
	return m[1], start, end
}

func parseInts(s string) ([]int, error) {
	var out []int
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, fmt.Errorf("not a line number: %q", p)
		}
		out = append(out, n)
	}
	return out, nil
}
