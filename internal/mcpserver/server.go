// Package mcpserver serves the engine's questions as MCP tools over stdio. Each
// tool answers with the same text as the matching CLI command.
package mcpserver

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Taka-S-dev/ctrail/internal/cli"
	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/progresswin"
	"github.com/Taka-S-dev/ctrail/internal/render"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

const instructions = `Reads a C/C++ tree through gtags, ctags and ripgrep. Every location is file:line relative to the root; pass paths back as they are.
Start with status: it says whether the indexes exist and are fresh. A stale index misses code added after it was built; answers that rely on it then end with a warning, and def marks lines it had to find again (healed) or could not place (moved). Say the index is stale when you report a location.
To understand one function, call context first: it returns the signature, the body (trimmed when long), the calls, where calls through function pointers go and the callers in one answer.
Pick the narrowest question: logsite (log or error text to the source line that prints it; use it before grep), stack (a pasted backtrace or oops to each frame's definition, with each caller-callee hop checked), def (where), callers (who calls), callees (what it calls), refs (every use, for fields/globals/macros; assign=true writes, read=true reads, receiver for one receiver), path (how A reaches B; all=true for several paths), impact (what a change can reach; signature=true for what a signature change must touch), body (read one function), locks (locks taken, held at each call, left held; callers held=true for the locks held at each call of F), exits (returns, gotos, cleanup under each label and acquires a path may not release), raises (which errors a function can end in), hooks (function-pointer variables with their calls and sets), members (fields of a struct in declaration order; layout=true estimates offsets), macro (value of a #define), expand (an expression or line with its macros expanded), enum (values of an enum), value (which constant a number is), includers (what a header change reaches), unused (dead static functions; global=true for non-static ones), cycles (recursion and include cycles), hubs (most-called functions, most-included headers). format=dot|mermaid returns a graph.
locks, exits and raises are heuristics that read the text without compiling it: report what they flag as candidates and read the lines first.
Nothing is compiled: calls through function pointers are followed only where the functions are stored by name or in a table of a known type, and calls built by macros with ## are not seen, so "no callers" means "no callers seen", not "unused". callees names up to 5 targets for each call through a function pointer; targets lists all the functions a member or a pointer variable (a hook) can hold, and callers on a hook variable lists the calls made through it. Rows carry when (the if/case a call runs under) and #if conditions; NAME@FILE picks one of several same-named static functions; a C++ qualified name (ns::foo, Class::method, ::foo) picks definitions by their ctags scope in def, body, callees and callers (callers then drops calls written with another scope), while refs matches only the last name (overloads, templates and operators are not told apart); impact_diff takes a whole patch.
To evaluate #if, pass a build profile (defines, undefs, config: a .config or a header such as autoconf.h) or set a default in .ctrail/config.json: rows under a false #if are marked compiled out by the profile and only_built drops them; path never uses such calls; names the profile does not give stay unknown. Without a profile, #if is only reported, never evaluated.`

// Serve は root を対象に MCP サーバーを stdio で動かす。
func Serve(ctx context.Context, root string) error {
	e, err := engine.New(root)
	if err != nil {
		return err
	}
	// 起動したままなので、索引の読み込みを先に裏で始めておく。
	// 鮮度は問い合わせのときに判定する（控えを使い回すので毎回は走査しない）
	if search.CtagsIndexed(e.Root) {
		search.CtagsMacroWarmup(e.Root)
	}
	search.GtagsWarmupAsync(e.Root)

	s := mcp.NewServer(&mcp.Implementation{Name: "ctrail", Version: cli.Version}, &mcp.ServerOptions{Instructions: instructions})
	register(s, e)
	return s.Run(ctx, &mcp.StdioTransport{})
}

// alwaysLoad は、ツールの定義を後から検索して読み込むクライアントに、最初から読み込んで
// おくよう頼む印。調査の起点になるツールにだけ付ける（全部に付けると、遅れて読み込む
// 仕組みが減らそうとしている定義の量がそのまま戻る）。付けないと、エージェントには
// 自前の grep と Read しか見えず、そちらで読み始めてしまう。
var alwaysLoad = mcp.Meta{"anthropic/alwaysLoad": true}

// text は結果を文章で返す。json=true なら JSON で返す。
func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// mcpMaxChars は文章の答えの既定の上限。これを超えるとクライアントが答えをファイルに
// 逃がし、エージェントがそれを読み直すことになる
const mcpMaxChars = 24000

func out(o JSONOpt, v any, draw func() string) (*mcp.CallToolResult, any, error) {
	if err := render.CheckMaxChars(o.MaxChars); err != nil {
		return nil, nil, err
	}
	return fitOut(o, v, draw)
}

// fitOut は out の本体。max_chars はもう確かめてある（注意の分を引いた残りを渡せる）
func fitOut(o JSONOpt, v any, draw func() string) (*mcp.CallToolResult, any, error) {
	max := o.MaxChars
	if max <= 0 {
		max = mcpMaxChars
	}
	if o.JSON {
		// JSON も同じ上限に収める（詰めて書き、一覧の後ろを落として "output_cut" で言う）。
		// 答えが配列で欄を足せなければ、切ったことを別の段落で言う
		b, note, err := render.FitJSON(v, max, false)
		if err != nil {
			return nil, nil, err
		}
		r := text(string(b))
		if note != "" && !strings.Contains(string(b), `"`+render.JSONCutKey+`"`) {
			r.Content = append(r.Content, &mcp.TextContent{Text: note})
		}
		return r, nil, nil
	}
	return text(render.Fit(draw(), max)), nil, nil
}

// outIndexed は索引に頼る答えを返す。索引が古ければ注意を別の段落で添える
// （JSON の本体は1つの値のまま読めるようにする）。
func outIndexed(e *engine.Engine, o JSONOpt, v any, draw func() string) (*mcp.CallToolResult, any, error) {
	// 小さすぎる max_chars は、注意を引いた残りで判定する前に断る
	if err := render.CheckMaxChars(o.MaxChars); err != nil {
		return nil, nil, err
	}
	w := e.AnswerWarning(v)
	r, sc, err := fitOut(reserveFor(o, w), v, draw)
	if err != nil || r == nil {
		return r, sc, err
	}
	if w != "" {
		// JSON の本体にも "warnings" で入れる（オブジェクトのときだけ）。別の段落は今までどおり
		if t, ok := r.Content[0].(*mcp.TextContent); ok && o.JSON {
			b, _ := render.AddJSONWarnings([]byte(t.Text), []string{w})
			t.Text = string(b)
		}
		if !o.JSON {
			w = fitWarning(r, w, o.MaxChars)
		}
		r.Content = append(r.Content, &mcp.TextContent{Text: w})
	}
	return r, sc, nil
}

// fitWarning は、答えの段落と合わせて max 文字を超えないように注意 w を詰める。
// max は CheckMaxChars を通った値なので、ふつうは注意がそのまま入る
func fitWarning(r *mcp.CallToolResult, w string, max int) string {
	if max <= 0 {
		max = mcpMaxChars
	}
	used := 0
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			used += utf8.RuneCountInString(t.Text)
		}
	}
	if left := max - used; utf8.RuneCountInString(w) > left {
		if left < 0 {
			left = 0
		}
		w = string([]rune(w)[:left])
	}
	return w
}

// reserveFor は、答え（文章、JSON）に注意 w を添えるとき、その長さを max_chars から先に引く
// （後から足すと上限を超える）。
func reserveFor(o JSONOpt, w string) JSONOpt {
	if w == "" {
		return o
	}
	max := o.MaxChars
	if max <= 0 {
		max = mcpMaxChars
	}
	o.MaxChars = max - utf8.RuneCountInString(w)
	if o.MaxChars < 1 {
		o.MaxChars = 1
	}
	return o
}

// GraphOpt は答えをグラフの記述で返す指定（format）。
type GraphOpt struct {
	Format string `json:"format,omitempty" jsonschema:"dot or mermaid: return the answer as a Graphviz or Mermaid graph instead of text (json is ignored then)"`
}

// outGraph は format が空なら outIndexed と同じ。グラフの形式なら graph の記述を返す
// （max_chars を超えれば、根に近い辺と節点から残して収める。途中の文字で切ると描けない）。
// 索引の注意は、描けるままにするためグラフとは別の段落で添える。
func outGraph(e *engine.Engine, o JSONOpt, g GraphOpt, v any, draw func() string, graph func(string) string) (*mcp.CallToolResult, any, error) {
	switch {
	case g.Format == "" || g.Format == "text":
		if e == nil {
			return out(o, v, draw)
		}
		return outIndexed(e, o, v, draw)
	case !render.IsGraphFormat(g.Format):
		return nil, nil, errors.New("format must be " + strings.Join(render.GraphFormats, " or ") + " (or omitted for text)")
	}
	max := o.MaxChars
	if max <= 0 {
		max = mcpMaxChars
	}
	r := text(render.FitGraph(graph(g.Format), g.Format, max))
	if e != nil {
		if w := e.AnswerWarning(v); w != "" {
			r.Content = append(r.Content, &mcp.TextContent{Text: w})
		}
	}
	return r, nil, nil
}

// ProfileOpt はビルドの設定（profile）。渡すと、行を囲む #if を評価する。
type ProfileOpt struct {
	Defines   []string `json:"defines,omitempty" jsonschema:"what this build defines: NAME or NAME=VALUE; rows under an #if that is false for them are marked compiled out by the profile, names not given stay unknown"`
	Undefs    []string `json:"undefs,omitempty" jsonschema:"names this build leaves undefined"`
	Config    string   `json:"config,omitempty" jsonschema:"a Linux .config or a header of #define lines (autoconf.h, pg_config.h), relative to the root; Kconfig select/depends on are not followed"`
	OnlyBuilt bool     `json:"only_built,omitempty" jsonschema:"leave out rows the profile compiles out"`
	NoProfile bool     `json:"no_profile,omitempty" jsonschema:"ignore the default profile in .ctrail/config.json"`
}

// ProfileMarkOpt は、行に設定での答えを添えるだけのツール（行を落とさない）の設定。
type ProfileMarkOpt struct {
	Defines   []string `json:"defines,omitempty" jsonschema:"what this build defines: NAME or NAME=VALUE; rows under an #if that is false for them are marked compiled out by the profile, names not given stay unknown"`
	Undefs    []string `json:"undefs,omitempty" jsonschema:"names this build leaves undefined"`
	Config    string   `json:"config,omitempty" jsonschema:"a Linux .config or a header of #define lines (autoconf.h, pg_config.h), relative to the root; Kconfig select/depends on are not followed"`
	NoProfile bool     `json:"no_profile,omitempty" jsonschema:"ignore the default profile in .ctrail/config.json"`
}

func (p ProfileMarkOpt) spec() engine.ProfileSpec {
	return ProfileOpt{Defines: p.Defines, Undefs: p.Undefs, Config: p.Config, NoProfile: p.NoProfile}.spec()
}

func (p ProfileOpt) spec() engine.ProfileSpec {
	s := engine.ProfileSpec{Defines: p.Defines, Undefs: p.Undefs, NoDefault: p.NoProfile, OnlyBuilt: p.OnlyBuilt}
	if p.Config != "" {
		s.Configs = []string{p.Config}
	}
	return s
}

type JSONOpt struct {
	JSON     bool `json:"json,omitempty" jsonschema:"return JSON instead of the short text form"`
	MaxChars int  `json:"max_chars,omitempty" jsonschema:"cut the answer (text, JSON or graph) to this many characters, keeping the hint lines (default 24000; 0 or at least 300, smaller values are rejected)"`
}

type statusIn struct {
	Coverage bool `json:"coverage,omitempty" jsonschema:"also count the source-like files (.c .h .y .l .pc .pgc .inc .def ...) that the gtags and ctags indexes leave out, per extension and top directory: code in them is seen only by search"`
	JSONOpt
}

type indexIn struct {
	Update bool   `json:"update,omitempty" jsonschema:"update the gtags index incrementally instead of rebuilding it"`
	Only   string `json:"only,omitempty" jsonschema:"gtags or ctags to build only one of them"`
	JSONOpt
}

type defIn struct {
	Words []string `json:"words" jsonschema:"one or more identifiers to resolve"`
	File  string   `json:"file,omitempty" jsonschema:"the file you are reading; definitions near it rank first"`
	Dir   string   `json:"dir,omitempty" jsonschema:"only definitions under this directory"`
	Info  bool     `json:"info,omitempty" jsonschema:"add each function's full signature and the comment above it, and a #define's full text, so the body often need not be read"`
	Line  int      `json:"line,omitempty" jsonschema:"with file: the line where the names are used; a parameter or local variable there wins (it hides functions of the same name), then definitions in that file"`
	JSONOpt
}

type symIn struct {
	Pattern string `json:"pattern" jsonschema:"regex over symbol names, e.g. recipe.*(save|write)"`
	Kind    string `json:"kind,omitempty" jsonschema:"func, define, typedef, struct, enum, enum_member, member, var or union"`
	Case    bool   `json:"case,omitempty" jsonschema:"case-sensitive (default: ignore case)"`
	Limit   int    `json:"limit,omitempty" jsonschema:"most results (default 50, max 200)"`
	Path    string `json:"path,omitempty" jsonschema:"only symbols whose path contains this"`
	JSONOpt
}

type searchIn struct {
	Pattern  string `json:"pattern" jsonschema:"text, or a regex with regex=true"`
	Regex    bool   `json:"regex,omitempty" jsonschema:"treat the pattern as a regular expression (default literal)"`
	Word     bool   `json:"word,omitempty" jsonschema:"whole words only"`
	Case     bool   `json:"case,omitempty" jsonschema:"case-sensitive (by default only when the pattern has an upper-case letter)"`
	Glob     string `json:"glob,omitempty" jsonschema:"only files matching this glob, e.g. *.c or !test/**"`
	Dir      string `json:"dir,omitempty" jsonschema:"only under this directory"`
	Context  int    `json:"context,omitempty" jsonschema:"lines of context per hit, 0-8 (default 0)"`
	Limit    int    `json:"limit,omitempty" jsonschema:"most hits (default 100)"`
	Offset   int    `json:"offset,omitempty" jsonschema:"skip this many hits (paging)"`
	Encoding string `json:"encoding,omitempty" jsonschema:"force sjis, euc-jp, utf-16le or utf-16be (default auto)"`
	Group    string `json:"group,omitempty" jsonschema:"func, file or dir: count the hits per enclosing function, file or directory instead of listing them; every hit is counted and limit caps the groups shown"`
	Files    bool   `json:"files,omitempty" jsonschema:"list only the files with their hit counts"`
	JSONOpt
}

type refsIn struct {
	Word     string `json:"word" jsonschema:"symbol to look for: field, global, macro, enum constant or function"`
	Assign   bool   `json:"assign,omitempty" jsonschema:"only lines that write the symbol, also through WRITE_ONCE, atomic ops, memcpy and macros or functions that write their argument; addresses passed to functions of unknown body come apart as may_write"`
	Read     bool   `json:"read,omitempty" jsonschema:"only lines that read the symbol; x++ and x += 1 count as read and write, &x as address taken; each line is marked"`
	Filter   string `json:"filter,omitempty" jsonschema:"narrow before the cap: space = AND, -word excludes, path:x matches the path"`
	Group    string `json:"group,omitempty" jsonschema:"count per value, func or file instead of listing; two levels like value,func"`
	Sample   *int   `json:"sample,omitempty" jsonschema:"locations per group, 0-2 (default 1)"`
	Dir      string `json:"dir,omitempty" jsonschema:"only under this directory"`
	Limit    int    `json:"limit,omitempty" jsonschema:"most references (default 100)"`
	Type     string `json:"type,omitempty" jsonschema:"only uses as a member of this struct or typedef: state of SSL, not every state member in the tree"`
	Global   bool   `json:"global,omitempty" jsonschema:"only uses as a variable, leaving out struct members of the same name"`
	Receiver string `json:"receiver,omitempty" jsonschema:"only member uses through this receiver expression, compared as text: MyProc keeps MyProc->lwWaiting but not waiter->lwWaiting; a trailing * matches a prefix (s->s3*)"`
	ProfileOpt
	JSONOpt
}

type callersIn struct {
	Word  string `json:"word" jsonschema:"function name"`
	Depth int    `json:"depth,omitempty" jsonschema:"levels to walk up, 1-5 (default 1); each level fans out"`
	Dir   string `json:"dir,omitempty" jsonschema:"only callers under this directory"`
	Glob  string `json:"glob,omitempty" jsonschema:"only callers in files matching this glob"`
	Arg   int    `json:"arg,omitempty" jsonschema:"1-based argument position: show what each call passes there, with counts per value (who passes NULL, which lengths)"`
	Value string `json:"value,omitempty" jsonschema:"with arg: keep only calls whose argument matches this, as text, a regex over the whole argument, or the same value once macros are computed (GIN_EXCLUSIVE matches BUFFER_LOCK_EXCLUSIVE)"`
	Held  bool   `json:"held,omitempty" jsonschema:"show the locks each caller holds at the call line, and with depth >= 2 the locks the callers above hold (heuristic, from the same scan as the locks tool)"`
	Group string `json:"group,omitempty" jsonschema:"func, file or dir: count the direct calls per group instead of listing them"`
	GraphOpt
	ProfileOpt
	JSONOpt
}

type locksIn struct {
	Word string `json:"word,omitempty" jsonschema:"function name (resolved to its definition)"`
	File string `json:"file,omitempty" jsonschema:"file of the function; use with line to pick one of several definitions"`
	Line int    `json:"line,omitempty" jsonschema:"any line inside the function"`
	All  bool   `json:"all,omitempty" jsonschema:"keep calls to macros (Assert, getters) in the list of calls made with a lock held"`
	JSONOpt
}

type calleesIn struct {
	Word    string `json:"word,omitempty" jsonschema:"function name (resolved to its definition)"`
	File    string `json:"file,omitempty" jsonschema:"file of the function; use with line to pick one of several definitions"`
	Line    int    `json:"line,omitempty" jsonschema:"any line inside the function"`
	EndLine int    `json:"end_line,omitempty" jsonschema:"with file and line: look only at line..end_line instead of the whole function (one branch or case, or a function the scanner does not recognize)"`
	Depth   int    `json:"depth,omitempty" jsonschema:"levels to walk down, 1-5 (default 1)"`
	All     bool   `json:"all,omitempty" jsonschema:"keep macros, types and members instead of listing them as excluded"`
	Preview int    `json:"preview,omitempty" jsonschema:"first N lines of each callee worth following"`
	Info    bool   `json:"info,omitempty" jsonschema:"add the signature of each callee worth following"`
	GraphOpt
	ProfileOpt
	JSONOpt
}

type pathIn struct {
	From  string `json:"from" jsonschema:"function the path starts at (the outer caller)"`
	To    string `json:"to" jsonschema:"function the path ends at"`
	Depth int    `json:"depth,omitempty" jsonschema:"most hops (default 4, max 10)"`
	Dir   string `json:"dir,omitempty" jsonschema:"only through code under this directory"`
	All   bool   `json:"all,omitempty" jsonschema:"return several paths that differ in at least one function, shortest first (slower: one search per path)"`
	Max   int    `json:"max,omitempty" jsonschema:"with all: most paths to return (default 3, max 10)"`
	GraphOpt
	ProfileOpt
	JSONOpt
}

type impactIn struct {
	Word  string `json:"word" jsonschema:"function, macro, variable, type or member that will change"`
	Depth int    `json:"depth,omitempty" jsonschema:"levels of callers to follow, 1-6 (default 3)"`
	Dir   string `json:"dir,omitempty" jsonschema:"only under this directory"`
	Limit int    `json:"limit,omitempty" jsonschema:"stop after this many functions (default 200)"`
	Type  string `json:"type,omitempty" jsonschema:"for a struct member: only its uses as a member of this struct or typedef"`
	// Signature は呼び出し元を辿らず、シグネチャの変更で直す所を並べる
	Signature bool `json:"signature,omitempty" jsonschema:"for a function whose signature will change: list what has to change instead of the callers (declarations, every call with its argument count, places that store it, function-pointer types with the same signature, macros)"`
	GraphOpt
	ProfileOpt
	JSONOpt
}

type impactDiffIn struct {
	Diff  string `json:"diff" jsonschema:"a unified diff (git diff, svn diff, diff -u output)"`
	Depth int    `json:"depth,omitempty" jsonschema:"levels of callers to follow from each changed function, 1-6, counted as in impact (default 3)"`
	Dir   string `json:"dir,omitempty" jsonschema:"only under this directory"`
	JSONOpt
}

type bodyIn struct {
	Word       string `json:"word,omitempty" jsonschema:"function name (resolved to its definition)"`
	File       string `json:"file,omitempty" jsonschema:"file of the function"`
	Line       int    `json:"line,omitempty" jsonschema:"any line inside the function"`
	At         []int  `json:"at,omitempty" jsonschema:"only the switch cases containing these lines"`
	Containing string `json:"containing,omitempty" jsonschema:"only the switch cases mentioning this text"`
	JSONOpt
}

type raisesIn struct {
	Word  string   `json:"word,omitempty" jsonschema:"function name (resolved to its definition)"`
	File  string   `json:"file,omitempty" jsonschema:"file of the function; use with line to pick one of several definitions"`
	Line  int      `json:"line,omitempty" jsonschema:"any line inside the function"`
	Depth int      `json:"depth,omitempty" jsonschema:"levels of callees to walk down, 1-5 (default 2)"`
	Level []string `json:"level,omitempty" jsonschema:"only these levels: PANIC, BUG, abort, exit, FATAL, SSL fatal, ERROR, openssl error, level from variable, WARN, logs an error, assert"`
	ProfileMarkOpt
	JSONOpt
}

type exitsIn struct {
	Word  string   `json:"word,omitempty" jsonschema:"function name (resolved to its definition)"`
	File  string   `json:"file,omitempty" jsonschema:"file of the function"`
	Line  int      `json:"line,omitempty" jsonschema:"any line inside the function"`
	Pairs []string `json:"pairs,omitempty" jsonschema:"more acquire:release pairs to check, e.g. ext4_find_entry:brelse; * matches the same stem on both sides, a|b lists names"`
	ProfileMarkOpt
	JSONOpt
}

type fileIn struct {
	File string `json:"file" jsonschema:"path relative to the root, or absolute"`
	JSONOpt
}

type readIn struct {
	File  string `json:"file" jsonschema:"path relative to the root, or absolute"`
	Start int    `json:"start,omitempty" jsonschema:"first line, 1-based (without end: 40 lines)"`
	End   int    `json:"end,omitempty" jsonschema:"last line, inclusive"`
	JSONOpt
}

type ifdefIn struct {
	File string `json:"file" jsonschema:"path relative to the root, or absolute"`
	Line int    `json:"line" jsonschema:"1-based line"`
	ProfileMarkOpt
	JSONOpt
}

type contextIn struct {
	Word  string   `json:"word,omitempty" jsonschema:"function name (NAME@FILE picks one of several)"`
	Words []string `json:"words,omitempty" jsonschema:"several function names (up to 5) instead of word: the context of each, led by the call paths linking each name to the next"`
	File  string   `json:"file,omitempty" jsonschema:"file of the function; use with line instead of word"`
	Line  int      `json:"line,omitempty" jsonschema:"any line inside the function"`
	JSONOpt
}

type stackIn struct {
	Text  string `json:"text" jsonschema:"a pasted backtrace: gdb bt, AddressSanitizer/UBSan or Valgrind report, Linux oops Call Trace, WinDbg or Visual Studio call stack, addr2line -f output, or function names one per line"`
	Order string `json:"order,omitempty" jsonschema:"inner: the list starts at the crashing function (as debuggers print); outer: it starts at the outermost caller. Default: inner for backtraces; for a list of names, the order in which more calls connect"`
	JSONOpt
}

type logsiteIn struct {
	Text  string `json:"text" jsonschema:"a pasted log line or error message (values and prefixes may stay in), or a printf format string"`
	Dir   string `json:"dir,omitempty" jsonschema:"only sources under this directory"`
	Limit int    `json:"limit,omitempty" jsonschema:"most places to show (default 10, max 50)"`
	JSONOpt
}

type unusedIn struct {
	Scope  string `json:"scope,omitempty" jsonschema:"a directory or file (default: the whole tree)"`
	Global bool   `json:"global,omitempty" jsonschema:"judge the functions with external linkage instead: those nothing in the whole tree calls or references (from the gtags reference index)"`
	JSONOpt
}

type membersIn struct {
	Type   string `json:"type" jsonschema:"a typedef name or struct/union tag (SSL, struct file, ssl_st)"`
	Layout bool   `json:"layout,omitempty" jsonschema:"estimate each member's offset and size with natural alignment; stops at a member of unknown size"`
	ABI    string `json:"abi,omitempty" jsonschema:"ABI for layout: lp64 (default), ilp32 or llp64 (64-bit Windows)"`
	JSONOpt
}

type typeofIn struct {
	File string `json:"file" jsonschema:"path relative to the root, or absolute"`
	Line int    `json:"line" jsonschema:"1-based line where the expression is used"`
	Expr string `json:"expr" jsonschema:"a variable or member chain: s, s->method, file.f_op"`
	JSONOpt
}

type targetsIn struct {
	Member string `json:"member,omitempty" jsonschema:"the function-pointer member (ssl_read); with file and line, picks one of several calls on that line"`
	Type   string `json:"type,omitempty" jsonschema:"only members of this struct or typedef; needed to read tables filled by position"`
	File   string `json:"file,omitempty" jsonschema:"file of a call through the member (as callees lists under indirect)"`
	Line   int    `json:"line,omitempty" jsonschema:"line of that call; the member and the owner type are read from it"`
	Dir    string `json:"dir,omitempty" jsonschema:"only assignments under this directory"`
	JSONOpt
}

type includesIn struct {
	File  string `json:"file" jsonschema:"path relative to the root, or absolute"`
	Depth int    `json:"depth,omitempty" jsonschema:"levels to follow (includes: default 1, max 6; includers: default 0 walks until nothing new appears, max 30)"`
	// 以下は includers だけ
	Sources bool   `json:"sources,omitempty" jsonschema:"includers only: list only the source files (.c, .cpp, ...) reached; counts stay for all files"`
	Dir     string `json:"dir,omitempty" jsonschema:"includers only: list only the files under this directory; counts stay for all files"`
	Count   bool   `json:"count,omitempty" jsonschema:"includers only: return only the numbers (files and source files, per level)"`
	GraphOpt
	JSONOpt
}

type macroIn struct {
	Names []string `json:"names" jsonschema:"one or more #define names"`
	ProfileMarkOpt
	JSONOpt
}

type expandIn struct {
	Expr  string            `json:"expr,omitempty" jsonschema:"the expression or statement to expand, e.g. SSL_CTX_set_mode(ctx, SSL_MODE_AUTO_RETRY)"`
	File  string            `json:"file,omitempty" jsonschema:"instead of expr: the file whose statement at line is expanded"`
	Line  int               `json:"line,omitempty" jsonschema:"line of the statement in file"`
	Steps bool              `json:"steps,omitempty" jsonschema:"show the text after each macro is expanded"`
	Use   map[string]string `json:"use,omitempty" jsonschema:"for a macro with several #defines, the one to use: name -> FILE or FILE:LINE"`
	Depth int               `json:"depth,omitempty" jsonschema:"expand only this many levels (1 = only the macros written in expr); 0 = all"`
	Keep  []string          `json:"keep,omitempty" jsonschema:"macros to leave unexpanded (list_first_entry, container_of)"`
	ProfileMarkOpt
	JSONOpt
}

type enumIn struct {
	Name string `json:"name" jsonschema:"enum tag, typedef name or the name of one member"`
	ProfileMarkOpt
	JSONOpt
}

type valueIn struct {
	Value  string `json:"value" jsonschema:"the number to look up: decimal, 0x hex or negative (as a log prints it)"`
	Prefix string `json:"prefix,omitempty" jsonschema:"only names starting with this (SSL_R_, TLS_ST_); also follows more values written as expressions"`
	Limit  int    `json:"limit,omitempty" jsonschema:"most matches to list (default 100)"`
	Bits   bool   `json:"bits,omitempty" jsonschema:"read the value as flags: the single-bit constants whose bits make it up (with prefix, one family such as O_ or GFP_), and the bits left over"`
	ProfileMarkOpt
	JSONOpt
}

type statesIn struct {
	Var  string `json:"var" jsonschema:"state variable name without the struct prefix (hand_state, not s->hand_state)"`
	Dir  string `json:"dir,omitempty" jsonschema:"only under this directory"`
	Glob string `json:"glob,omitempty" jsonschema:"only files matching this glob"`
	Type string `json:"type,omitempty" jsonschema:"the variable is a member of this struct or typedef; leaves out same-named members of other structs"`
	GraphOpt
	JSONOpt
}

type cyclesIn struct {
	Scope    string `json:"scope,omitempty" jsonschema:"a directory or file (default: the whole tree)"`
	Includes bool   `json:"includes,omitempty" jsonschema:"#include cycles instead of recursion"`
	GraphOpt
	JSONOpt
}

type hooksIn struct {
	Scope string `json:"scope,omitempty" jsonschema:"a directory or file where the variables are declared (default: the whole tree)"`
	ProfileMarkOpt
	JSONOpt
}

type hubsIn struct {
	Scope   string `json:"scope,omitempty" jsonschema:"a directory or file (default: the whole tree)"`
	Headers bool   `json:"headers,omitempty" jsonschema:"rank headers by how many source files under the scope include them, instead of functions"`
	Top     int    `json:"top,omitempty" jsonschema:"rows per list (default 20)"`
	JSONOpt
}

type structureIn struct {
	Focus string `json:"focus,omitempty" jsonschema:"one part of the tree, e.g. ssl/record; omit for the whole tree"`
	Top   int    `json:"top,omitempty" jsonschema:"rows per list (default 40 edges; 100 symbols for an edge)"`
	Build bool   `json:"build,omitempty" jsonschema:"build the map first; it reads the whole index (seconds to a minute), so ask the user on a large tree"`
	Depth int    `json:"depth,omitempty" jsonschema:"fold the whole-tree map at this directory depth, 1 to 20 (default 0: automatic); not with focus"`
	Files bool   `json:"files,omitempty" jsonschema:"with focus: list the files inside it one by one instead of folding subdirectories"`
	From  string `json:"from,omitempty" jsonschema:"with to: the left label of one from>to edge; returns the symbols that make up that edge, with where each is defined and which files use it. Ask with the same focus, files and depth as the answer the edge came from"`
	To    string `json:"to,omitempty" jsonschema:"the right label of the edge given in from"`
	JSONOpt
}

func register(s *mcp.Server, e *engine.Engine) {
	s.AddReceivingMiddleware(annotateTools)
	mcp.AddTool(s, &mcp.Tool{Meta: alwaysLoad, Name: "status", Description: "Root, whether the gtags/ctags indexes exist and are fresh, which tools are installed, and what to do next. Call it first: a stale index misses code added after it was built."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in statusIn) (*mcp.CallToolResult, any, error) {
			r := e.Status()
			if in.Coverage {
				cov := e.IndexCoverage(ctx)
				r.Coverage = &cov
			}
			return out(in.JSONOpt, r, func() string { return render.Status(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "index", Description: "Build (or with update=true, incrementally update) the gtags and ctags indexes at the root, both at once. Writes GTAGS/GRTAGS/GPATH and tags there. A rebuild is made aside and swapped in, so other tools keep answering from the old index meanwhile. Sends notifications/progress (files done, elapsed) when the call carries a progressToken, opens a terminal window on the user's screen showing the progress (unless turned off), and writes the same numbers to .ctrail/indexing.json."},
		func(ctx context.Context, req *mcp.CallToolRequest, in indexIn) (*mcp.CallToolResult, any, error) {
			if in.Only != "" && in.Only != "gtags" && in.Only != "ctags" {
				return nil, nil, errors.New("only must be gtags or ctags (or omitted for both)")
			}
			opt := engine.IndexOptions{Gtags: in.Only != "ctags", Ctags: in.Only != "gtags", Update: in.Update}
			// 人が様子を見られるよう、進み具合の窓を開く（開けなければ何もしない）
			progresswin.Open(e.Root, time.Now())
			r := e.Index(ctx, opt, indexProgressNotifier(ctx, req))
			res, v, err := out(in.JSONOpt, r, func() string { return render.Index(r) })
			// 索引づくりの失敗はツールの失敗として返す（CLI は 1 で終わる）
			for _, st := range r.Steps {
				if !st.OK && res != nil {
					res.IsError = true
				}
			}
			return res, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Meta: alwaysLoad, Name: "def", Description: "Where identifiers are defined: gtags, then ctags, then a text scan. Hits are sorted func > define > typedef > others, so the first hit is usually the implementation. Pass several words at once instead of calling once per name. An empty answer carries a hint saying why (a macro without a line, no index, ...)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in defIn) (*mcp.CallToolResult, any, error) {
			if in.Line > 0 && in.File == "" {
				return nil, nil, errors.New("line needs file: pass the file where the names are used")
			}
			rs := e.Definitions(ctx, in.Words, in.File, in.Dir)
			if in.File != "" && in.Line > 0 {
				rs = rs[:0]
				for _, w := range in.Words {
					r, err := e.DefinitionAt(ctx, w, in.File, in.Line)
					if err != nil {
						return nil, nil, err
					}
					rs = append(rs, r)
				}
			}
			if in.Info {
				e.AddInfo(rs)
			}
			return outIndexed(e, in.JSONOpt, rs, func() string { return render.Definitions(rs) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "sym", Description: "Find symbols by a regex over their NAMES (ctags index). Use it when you do not know the exact identifier, instead of guessing names through def."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in symIn) (*mcp.CallToolResult, any, error) {
			r, err := e.SymbolSearch(ctx, in.Pattern, in.Kind, in.Case, in.Limit, in.Path)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.SymbolSearch(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Meta: alwaysLoad, Name: "search", Description: "Text search with ripgrep, decoding SJIS/EUC-JP. Each C hit names its enclosing function ([func@line]) and the #if blocks around it: group hits by function and read each function once with body. For a wide pattern, group=func|file|dir counts every hit per function, file or directory, and files=true lists only the files with counts. Do not grep for assignments; refs with assign=true decides writes properly."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, any, error) {
			limit := in.Limit
			if limit == 0 {
				limit = 100
			}
			o := engine.SearchOptions{
				Pattern: in.Pattern, Dir: in.Dir, Glob: in.Glob, Case: in.Case, Word: in.Word,
				Regex: in.Regex, Encoding: in.Encoding, Context: in.Context, Limit: limit, Offset: in.Offset,
			}
			if in.Group != "" || in.Files {
				by := in.Group
				if in.Files {
					by = "file"
				}
				r, err := e.SearchGroups(ctx, o, by, limit, !in.Files)
				if err != nil {
					return nil, nil, err
				}
				return out(in.JSONOpt, r, func() string { return render.SearchGroups(r) })
			}
			r, err := e.Search(ctx, o)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Search(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "refs", Description: "Every place a symbol is USED, not only called: struct members, globals, enum constants and macros, which callers cannot see. assign=true keeps only writes (who sets this?); read=true keeps only reads (who looks at this?). group=value,func answers which value is set by which function on which lines in one call, counted over every hit. filter narrows before the cap."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in refsIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			o := engine.RefOptions{Word: in.Word, Dir: in.Dir, Limit: in.Limit, Assign: in.Assign, Read: in.Read, Filter: in.Filter, Group: in.Group, Sample: 1, Type: in.Type, Global: in.Global, Receiver: in.Receiver}
			// 0 は「位置は要らない」。書かれていないときだけ既定の 1
			if in.Sample != nil {
				o.Sample = *in.Sample
			}
			if o.Group != "" {
				r, err := e.GroupReferences(ctx, o)
				if err != nil {
					return nil, nil, err
				}
				return outIndexed(e, in.JSONOpt, r, func() string { return render.GroupedReferences(r) })
			}
			r, err := e.References(ctx, o)
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.References(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Meta: alwaysLoad, Name: "callers", Description: "Who calls a function, walking up (depth 1-5; start at 1, each level fans out). Each row shows the call line's text: judge from it whether it is a plain call, a function-pointer assignment or a macro. (registration) rows are file-scope uses with no name; [pointer table] rows are tables holding the function, followed by the code that calls through the table. grammar=true rows are yacc/lex rule actions (func is the rule); define rows only mention it in a macro body; teardown rows only pass it to an unregister/remove function. None of these three is walked further up."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in callersIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.CallersWith(ctx, engine.CallersOptions{Word: in.Word, Dir: in.Dir, Glob: in.Glob, Depth: in.Depth, Arg: in.Arg, Value: in.Value, Held: in.Held})
			if err != nil {
				return nil, nil, err
			}
			if err := render.CheckCallersGroup(in.Group); err != nil {
				return nil, nil, err
			}
			return outGraph(e, in.JSONOpt, in.GraphOpt, r, func() string { return render.CallersBy(r, in.Group) }, func(f string) string { return render.CallersGraph(r, f) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "locks", Description: "Lock context inside one function: each acquire and release (spin_lock, mutex_lock, down/up, rcu_read_lock, lock_sock, LWLockAcquire, LockBuffer, pthread_mutex_*, CRYPTO_THREAD_*, and names shaped like *_lock / *_unlock), the locks held at each call, the returns that leave a lock held, and releases of a lock not taken on that path. Followed per path through if/else, switch, loops and goto. START_CRIT_SECTION/END_CRIT_SECTION and HOLD_INTERRUPTS/RESUME_INTERRUPTS are tracked as held states. A heuristic: locks are matched by argument text (no aliasing); locks taken inside callees are seen when the name looks like a lock, or when x = F(...) calls a function that returns with x's lock held (one level). Calls to macros made with a lock held are left out unless all=true. Use callers held=true for the locks held at each call of a function (e.g. one ending in _locked)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in locksIn) (*mcp.CallToolResult, any, error) {
			r, err := e.LocksWith(ctx, engine.LocksOptions{Word: in.Word, File: in.File, Line: in.Line, All: in.All})
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Locks(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Meta: alwaysLoad, Name: "callees", Description: "What a function calls, with the most likely definition of each and how sure that pick is (high/medium/low; low may be the wrong definition). * marks callees worth following (not a macro, type or common primitive). Macros and types are dropped by default and listed by name. Calls through function pointers (struct members and function-pointer variables such as hooks) are listed separately, each with how many functions are stored in it and the first few, found the same way as targets."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in calleesIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.Callees(ctx, engine.CalleesOptions{Word: in.Word, File: in.File, Line: in.Line, EndLine: in.EndLine, Depth: in.Depth, KeepMacros: in.All, KeepTypes: in.All, Preview: in.Preview, Info: in.Info})
			if err != nil {
				return nil, nil, err
			}
			return outGraph(e, in.JSONOpt, in.GraphOpt, r, func() string { return render.Callees(r) }, func(f string) string { return render.CalleesGraph(r, f) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "path", Description: "One call path from one function down to another, and only that path. from = to asks for recursion: a loop of one or more calls back to the function. Prefer it over callers with a large depth when the question is how A reaches B. found=false means no direct chain was seen, not that it is unreachable: the answer says how far it searched (visited, depth_down, depth_up, elapsed, stopped_by) and, with no path or only a pointer path, where it could not go on (boundaries: pointer calls with no known target; stops: calls to functions or macros not defined in the tree, ##-built names, functions passed to outside functions). all=true returns up to max paths that each differ in at least one function."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in pathIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			if in.All {
				r, err := e.PathAll(ctx, in.From, in.To, in.Depth, in.Dir, in.Max)
				if err != nil {
					return nil, nil, err
				}
				return outGraph(e, in.JSONOpt, in.GraphOpt, r, func() string { return render.Paths(r) }, func(f string) string { return render.PathsGraph(r, f) })
			}
			r, err := e.Path(ctx, in.From, in.To, in.Depth, in.Dir)
			if err != nil {
				return nil, nil, err
			}
			return outGraph(e, in.JSONOpt, in.GraphOpt, r, func() string { return render.Path(r) }, func(f string) string { return render.PathGraph(r, f) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "impact", Description: "What a change to a function, macro, variable, type or member can reach: the functions that use it, then their callers, level by level, with the files grouped by directory, the entry points reached, and the places that pass it through function-pointer tables (which text search cannot follow further). signature=true answers what a signature change of a function has to touch instead."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in impactIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			if in.Signature {
				r, err := e.SignatureImpact(ctx, in.Word, in.Dir)
				if err != nil {
					return nil, nil, err
				}
				return outIndexed(e, in.JSONOpt, r, func() string { return render.SignatureImpact(r) })
			}
			r, err := e.Impact(ctx, engine.ImpactOptions{Word: in.Word, Depth: in.Depth, Dir: in.Dir, Limit: in.Limit, Type: in.Type})
			if err != nil {
				return nil, nil, err
			}
			return outGraph(e, in.JSONOpt, in.GraphOpt, r, func() string { return render.Impact(r) }, func(f string) string { return render.ImpactGraph(r, f) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "impact_diff", Description: "What a patch can reach: the functions, #defines and declarations its changed lines touch, then impact from each of them merged by function (nearest depth, which change reaches it), plus the source files reached through changed headers. Pass the text of a unified diff (git diff, svn diff, diff -u)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in impactDiffIn) (*mcp.CallToolResult, any, error) {
			r, err := e.DiffImpact(ctx, engine.DiffImpactOptions{Diff: in.Diff, Depth: in.Depth, Dir: in.Dir})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.DiffImpact(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Meta: alwaysLoad, Name: "body", Description: "The whole body of a function in one call, with line numbers. Pass word, or file+line when a name has several definitions. at (line numbers) or containing (text) returns only those switch cases of a large function."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bodyIn) (*mcp.CallToolResult, any, error) {
			r, err := e.FuncBody(ctx, engine.BodyOptions{Word: in.Word, File: in.File, Line: in.Line, At: in.At, Containing: in.Containing})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Body(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "raises", Description: "Which error and abort sites a function can reach: its own body and its callees depth levels down (default 2, bounded by time and fan-out), grouped by level: ereport/elog ERROR, FATAL, PANIC (or a level held in a variable), BUG/BUG_ON, panic, WARN, pr_err/dev_err/printk(KERN_ERR), ERR_raise/SSLerr/XXXerr, SSLfatal, abort/exit/assert. Each site has the call chain from the function, its when condition and #if. Calls through function pointers are not followed."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in raisesIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileMarkOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.Raises(ctx, engine.RaisesOptions{Word: in.Word, File: in.File, Line: in.Line, Depth: in.Depth, Level: in.Level})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Raises(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "exits", Description: "The error and cleanup paths of one function: every return and goto with its when condition, each goto label with the statements under it to the end of the function (noting fall-through to the next label) and the gotos that reach it. It also pairs common acquire/release calls (malloc/free, kmalloc/kfree, palloc/pfree, X_new/X_free, X_get/X_put, open/close, X_lock/X_unlock; add more with pairs) and flags returns and gotos that leave after an acquire without passing the release. The pairing is a heuristic over line order and conditions, not a proof."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in exitsIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileMarkOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.Exits(ctx, engine.ExitsOptions{Word: in.Word, File: in.File, Line: in.Line, Pairs: in.Pairs})
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Exits(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "symbols", Description: "The functions in one file with their line ranges. Use it, then body, instead of reading a whole file to find one function."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in fileIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Symbols(in.File)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Symbols(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "read", Description: "Read lines of a file, decoding SJIS/EUC-JP (a plain file reader mangles them silently). Always pass a range on large files."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in readIn) (*mcp.CallToolResult, any, error) {
			end := in.End
			if in.Start > 0 && end == 0 {
				end = in.Start + 39 // start だけなら 40 行（CLI の read FILE:N と同じ）
			}
			r, err := e.Read(in.File, in.Start, end)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Read(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "ifdef", Description: "The #if/#ifdef blocks around a line, outermost first. Without a build profile (defines, config, or the default in .ctrail/config.json) conditions are not evaluated, so report the guard instead of deciding whether the code is compiled in. With one, it answers active, inactive or unknown with the names that decided it; names the profile does not give stay unknown."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ifdefIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileMarkOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.Ifdef(ctx, in.File, in.Line)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Ifdef(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "states", Description: "Read a state variable as a transition table: from each state, which states it moves to, in which function, on which lines. The source state comes from the enclosing case or if, which a list of writes does not show."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in statesIn) (*mcp.CallToolResult, any, error) {
			r, err := e.StatesOf(ctx, in.Var, in.Type, in.Dir, in.Glob)
			if err != nil {
				return nil, nil, err
			}
			return outGraph(e, in.JSONOpt, in.GraphOpt, r, func() string { return render.States(r) }, func(f string) string { return render.StatesGraph(r, f) })
		})

	mcp.AddTool(s, &mcp.Tool{Meta: alwaysLoad, Name: "context", Description: "Start here to understand one function: its signature and comment, the body (long bodies keep the structurally important lines across the whole function: the head, critical sections, lock and unlock, WAL and journal calls, error sites, gotos and labels, returns and the interesting calls, with the skipped ranges counted and named), the calls worth following ranked by interest, the functions its calls through function pointers can reach, its callers with the conditions they call it under, and the structs in its signature. One call instead of def + body + callees + callers + targets. words=[A,B,C] reads several functions at once, led by the call paths linking each to the next (either direction)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in contextIn) (*mcp.CallToolResult, any, error) {
			if len(in.Words) > 0 {
				r, err := e.ContextMany(ctx, in.Words)
				if err != nil {
					return nil, nil, err
				}
				// 上限は関数ごとに割る（後ろから切ると、後の関数がまるごと消える）
				max := in.MaxChars
				if max <= 0 {
					max = mcpMaxChars
				}
				max -= utf8.RuneCountInString(e.StaleWarning())
				return outIndexed(e, in.JSONOpt, r, func() string { return render.ContextManyFit(r, max) })
			}
			r, err := e.Context(ctx, in.Word, in.File, in.Line)
			if err != nil {
				return nil, nil, err
			}
			// 上限は部分ごとに割る（本体から縮め、呼び出し先・呼び出し元を残す）
			max := in.MaxChars
			if max <= 0 {
				max = mcpMaxChars
			}
			max -= utf8.RuneCountInString(e.StaleWarning())
			return outIndexed(e, in.JSONOpt, r, func() string { return render.ContextFit(r, max) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "logsite", Description: "From a pasted log line or error message to the source lines that print it. Values (numbers, paths, quoted parts) may stay in the text: it searches the plain words, joins the C string literals of each statement (adjacent literals, escapes, PRIu64-style macros, _() and gettext_noop), and scores how much of the format matches the text in order, so the format wins over lines that only share a word. A format string (with %s, %d) is accepted too. Each place comes with the function, the call (ereport > errmsg, printk, pr_err), the log level when visible, the if/case it runs under and #if conditions. A message printed inside a wrapper's prefix (ext4_error's %pV) names that wrapper; an entry of a message table (OpenSSL reason strings) lists the code that raises it by its key. Many equally good places means the same text is printed from several sites."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in logsiteIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Logsite(ctx, engine.LogsiteOptions{Text: in.Text, Dir: in.Dir, Limit: in.Limit})
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Logsite(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "stack", Description: "From a pasted backtrace or crash dump to the source, with each hop checked. Each frame (func+0x1c/0x40, func (args) at file:line, module!func+0x12, file:line:col) is mapped to its definition: a same-named static is picked by the frame's file or by which one the outer frame calls, and the frame's line is checked to lie inside that function. Each adjacent pair is checked against the call graph: a direct call, through a wrapper macro, through a local function pointer, through a function-pointer member or hook (targets), or through one function missing from the stack (probably inlined); otherwise NOT SEEN (inlined, a tail call, a callback stored where the text does not show, or a wrong stack). Frames marked ? in an oops are left out of the links. Ends with the links it could not connect."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in stackIn) (*mcp.CallToolResult, any, error) {
			if in.Order != "" && in.Order != "inner" && in.Order != "outer" {
				return nil, nil, errors.New("order must be inner or outer (or omitted)")
			}
			r, err := e.Stack(ctx, engine.StackOptions{Text: in.Text, Order: in.Order})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Stack(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "unused", Description: "Static functions with no direct use found in their own file (and the .c files it #includes): candidates for dead code, handlers that were never registered, leftovers of calls removed under #if. A static function is callable only from its own translation unit, but uses the text does not show (names built with ##, a name in a string, a .c file #included elsewhere, generated code) are listed apart with maybe and a reason; a row without maybe means no use was seen, not that deleting it is proven safe. A row whose definition is under #if carries the condition (if), and compiled_out when the #if is known false (#if 0, a flag set nowhere in the tree such as NOT_USED, or off in the profile). Functions with external linkage are judged only with global=true (no use anywhere in the tree; entry points, export lists and export markers are left out, API declarations and assembly names are listed as maybe)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in unusedIn) (*mcp.CallToolResult, any, error) {
			r, err := e.UnusedWith(ctx, in.Scope, in.Global)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Unused(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "cycles", Description: "Recursion under a directory or file: functions that call themselves and groups of functions that call each other (strongly connected components of the direct-call graph), each with one loop and its call lines. includes=true finds #include cycles instead. Only direct calls between functions defined in the scope count: calls through function pointers and macros are not edges."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in cyclesIn) (*mcp.CallToolResult, any, error) {
			var r engine.CyclesResult
			var err error
			if in.Includes {
				r, err = e.IncludeCycles(ctx, in.Scope)
			} else {
				r, err = e.Cycles(ctx, in.Scope)
			}
			if err != nil {
				return nil, nil, err
			}
			return outGraph(nil, in.JSONOpt, in.GraphOpt, r, func() string { return render.Cycles(r) }, func(f string) string { return render.CyclesGraph(r, f) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "hooks", Description: "The function-pointer variables (hooks such as postgres planner_hook or ExecutorRun_hook) declared under a directory or file: where each is declared, every call through it, every place a value is set in it (with its when and #if conditions) and every place its previous value is saved (prev = X_hook; X_hook = mine;). Calls and sets are searched over the whole tree; assignments made outside the tree are not seen."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in hooksIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileMarkOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.Hooks(ctx, in.Scope)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Hooks(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "hubs", Description: "Where the calls concentrate under a directory or file: the functions with the most distinct callers (fan-in) and the most distinct callees (fan-out), common primitives (locks, memcpy, printk) left out. headers=true ranks headers by how many source files under the scope include them, directly and through other headers. A place to start reading, or what a change reaches widely."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in hubsIn) (*mcp.CallToolResult, any, error) {
			if in.Headers {
				r, err := e.HeaderHubs(ctx, in.Scope, in.Top)
				if err != nil {
					return nil, nil, err
				}
				return out(in.JSONOpt, r, func() string { return render.HeaderHubs(r) })
			}
			r, err := e.Hubs(ctx, in.Scope, in.Top)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Hubs(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "members", Description: "The members of a struct or union in declaration order with their types, typedefs followed (SSL -> ssl_st): the #if around each member, bit widths, array sizes with their values, and nested struct/union bodies. Function-pointer members are marked fp: calls through them are resolved with targets. layout=true adds estimated offsets and sizes for an ABI (an estimate from the source, not the compiler)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in membersIn) (*mcp.CallToolResult, any, error) {
			r, err := e.MembersWith(ctx, engine.MembersOptions{Type: in.Type, Layout: in.Layout, ABI: in.ABI})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Members(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "typeof", Description: "The struct type of a variable or member chain (s->method, file.f_op) at a line, from its declaration and the ctags type table. Casts and void pointers stop it."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in typeofIn) (*mcp.CallToolResult, any, error) {
			r, err := e.TypeOf(ctx, in.File, in.Line, in.Expr)
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.TypeOf(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "targets", Description: "Which functions a call through a function-pointer member or variable can reach: the functions put into that member by name (.read = f, p->read = f) and, when the owner type is known, by position in tables of that type ({ f, g }, also inside macros); a call through a named table (ops_x.read(...)) reaches only what that table holds; for a function-pointer variable ((*hook)(...)), the functions assigned to it anywhere in the tree. Pass file and line of an indirect call from callees, or member plus type, or the variable name. A parameter put into the member is reported as such: follow the callers of that function. Copies of the pointer are not visible."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in targetsIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Targets(ctx, engine.TargetsOptions{Member: in.Member, Struct: in.Type, File: in.File, Line: in.Line, Dir: in.Dir})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Targets(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "includes", Description: "The files a file #includes, resolved inside the tree, level by level. System headers outside the tree are left out; #if around an #include is not evaluated."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in includesIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Includes(ctx, in.File, in.Depth)
			if err != nil {
				return nil, nil, err
			}
			return outGraph(nil, in.JSONOpt, in.GraphOpt, r, func() string { return render.Includes(r) }, func(f string) string { return render.IncludesGraph(r, f) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "includers", Description: "The files that #include a file, level by level, up to the source files a header change reaches (they are counted). Same-named headers elsewhere are told apart by resolving each #include."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in includesIn) (*mcp.CallToolResult, any, error) {
			r, err := e.IncludersWith(ctx, engine.IncludersOptions{File: in.File, Depth: in.Depth, Sources: in.Sources, Dir: in.Dir, Count: in.Count})
			if err != nil {
				return nil, nil, err
			}
			return outGraph(nil, in.JSONOpt, in.GraphOpt, r, func() string { return render.Includes(r) }, func(f string) string { return render.IncludesGraph(r, f) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "macro", Description: "The integer value of #define macros, following other macros and arithmetic, bit and shift operators, with the intermediate macros it used. Without a build profile #if is not evaluated, so a macro defined in several branches is flagged; with one (defines, undefs, config) the profile's values are used (defines BLCKSZ=8192 gives BLCKSZ that value) and #defines it compiles out are skipped."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in macroIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileMarkOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.Macros(ctx, in.Names)
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Macros(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "expand", Description: "Expand the macros of one expression or statement as the C preprocessor would, from the #defines in the index: argument substitution, # and ##, __VA_ARGS__ and __VA_OPT__, and rescanning in which a macro is not expanded again inside its own expansion. steps=true shows the text after each outer expansion. Without a build profile #if is not evaluated: a macro with several #defines lists them with their #if conditions and marks the one used; with one (defines, config), the #define the profile keeps is used, and a name the profile gives a value (BLCKSZ=8192) is replaced by that value. A #define in a .c file counts only for that file (or for a call written in expr)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in expandIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileMarkOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.Expand(ctx, engine.ExpandOptions{Expr: in.Expr, File: in.File, Line: in.Line, Use: in.Use, Depth: in.Depth, Keep: in.Keep})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Expand(r, in.Steps) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "enum", Description: "The members of an enum with their values: implicit counting, explicit values computed through other members and macros, the #if each member sits under, and each member's comment. Pass the enum tag, the typedef name or one member's name. A value after an #if that changes the count is left empty with the reason."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in enumIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileMarkOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.Enum(ctx, in.Name)
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Enum(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "value", Description: "Which enum members and #defines equal a number, for a value seen in a log or a debugger (state=7, reason 0x10f). Each match has its file:line and its family (the enum, or the common name prefix of the #defines around it). Pass prefix to keep one family (SSL_R_, TLS_ST_); it is also faster and follows more values written as expressions. bits=true reads the value as flags: the single-bit constants that make it up, masks that fit, and the bits left over."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in valueIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileMarkOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.ValuesWith(ctx, engine.ValueOptions{Value: in.Value, Prefix: in.Prefix, Limit: in.Limit, Bits: in.Bits})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Values(r) })
		})

	mcp.AddTool(s, &mcp.Tool{Name: "structure", Description: "Which parts of the tree reference which, folded from the gtags index. Call it first for questions about the shape of the code (where to start reading, what a part depends on). With focus: who enters that part through which file, its internal links, and what it depends on. Edges are from>to:count. With from and to: which symbols make up one edge (what A uses from B), to pass to def or callers. Name-based: calls through function pointers are not seen and same-name symbols are left out."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in structureIn) (*mcp.CallToolResult, any, error) {
			o := engine.StructureOptions{Focus: in.Focus, Top: in.Top, Depth: in.Depth, Files: in.Files, From: in.From, To: in.To}
			// 組み合わせの誤りは地図を作る前に断る（build で待たせてから断らない）
			if err := engine.CheckStructureOptions(o); err != nil {
				return nil, nil, err
			}
			if in.Build {
				if err := e.BuildStructure(ctx, nil); err != nil {
					return nil, nil, err
				}
			}
			r, err := e.StructureWith(ctx, o)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Structure(r) })
		})
}
