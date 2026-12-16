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

const instructions = `Reads a C/C++ tree through gtags, ctags and ripgrep; nothing is compiled. Every location is file:line relative to the root; pass paths back as they are.
Answers that rely on a stale index end with a warning, and def marks lines it had to find again (healed) or could not place (moved): say the index is stale when you report a location. Call status when an answer warns or comes back empty; the index tool builds the indexes (it opens a progress window on the user's screen).
To understand a function, call context first: signature, body (trimmed when long), calls, pointer-call targets and callers in one answer (a callers call after it is redundant).
Which tool: log or error text -> logsite (before search); a backtrace -> stack; where defined -> def (half-known names: sym; a file's functions: symbols); who calls -> callers; what it calls -> callees; how A reaches B -> path; every use of a field, global or macro -> refs (assign=true writes, read=true reads; filter narrows before the cap, so assign=true filter=FLAG group=func sample=0 answers who sets a flag in one short call); what a change reaches -> impact (signature=true for a signature change), impact_diff for a patch; code -> body (a function) or read (lines); locks, exits and raises are heuristics: report what they flag as candidates and read the lines; hooks (function-pointer variables); members, typeof, targets (where a pointer call goes); macro, expand, enum, value (constants); ifdef; states (a state machine); includes, includers; unused, cycles, hubs, structure (the shape of the tree).
Calls through function pointers are followed only where the functions are stored by name or in a table of a known type, and calls built with ## are not seen, so "no callers" means "no callers seen", not "unused". Rows carry when (the if/case a call runs under) and #if conditions. NAME@FILE picks one of several same-named static functions; a C++ qualified name (ns::foo, Class::method) picks definitions by their ctags scope in def, body, callees and callers, while refs matches only the last name.
Text answers are cut at max_chars (default 24000; 0 = no cap) and the cut line says what to narrow; json=true and format=dot|mermaid return data or a graph. For a big answer prefer filter, group, dir and limit to json.
A build profile (defines NAME[=VALUE], undefs, config: .config or #define headers relative to the root; or a default in .ctrail/config.json, which no_profile ignores) makes #if evaluated: rows under a false #if are marked compiled out by the profile and only_built drops them; path never uses such calls; names the profile does not give stay unknown. In a Kbuild tree the profile also applies the Makefile conditions on whole files (obj-$(CONFIG_X) += foo.o): a file it leaves out is compiled out like a false #if. Without one, #if is only reported.`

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

// mcpMaxChars は文章の答えの既定の上限（入力の形の default）。これを超えるとクライアントが
// 答えをファイルに逃がし、エージェントがそれを読み直すことになる。0 は CLI と同じく切らない
const mcpMaxChars = 24000

func out(o JSONOpt, v any, draw func() string) (*mcp.CallToolResult, any, error) {
	if err := render.CheckMaxChars(o.MaxChars); err != nil {
		return nil, nil, err
	}
	return fitOut(o, v, draw)
}

// fitOut は out の本体。max_chars はもう確かめてある（注意の分を引いた残りを渡せる）
func fitOut(o JSONOpt, v any, draw func() string) (*mcp.CallToolResult, any, error) {
	// 書かれなければ入力の形の既定（mcpMaxChars）が入る。0 は CLI と同じく切らない
	max := o.MaxChars
	if o.JSON {
		// JSON も同じ上限に収める（詰めて書き、一覧の後ろを落として "output_cut" で言う）。
		// 答えが配列で欄を足せなければ、切ったことを別の段落で言う
		b, note, err := render.FitJSON(v, max, false)
		if err != nil {
			return nil, nil, err
		}
		inBody := strings.Contains(string(b), `"`+render.JSONCutKey+`"`)
		// 配列の答えは、切った知らせを別の段落で添える。その段落も上限の内に数え、
		// 超えるなら JSON の予算を知らせの分だけ下げて切り直す（知らせの数は変わりうるので数回）
		n := utf8.RuneCountInString
		for try := 0; try < 3 && note != "" && !inBody && max > 0 && n(string(b))+n(note) > max; try++ {
			budget := max - n(note) - 8
			if budget < render.MinMaxChars/2 {
				break
			}
			b2, note2, err := render.FitJSON(v, budget, false)
			if err != nil {
				return nil, nil, err
			}
			b, note = b2, note2
		}
		r := text(string(b))
		// 一覧を落としても収まらなかった JSON（オブジェクトでも）は、そのことを言う
		if note != "" && (!inBody || (max > 0 && n(string(b)) > max)) {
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
		// JSON のオブジェクトなら本体の "warnings" にだけ入れる（段落を足すと、つないで読む
		// クライアントには JSON でなくなる）。配列の答えは別の段落で添える
		if t, ok := r.Content[0].(*mcp.TextContent); ok && o.JSON {
			b, inBody := render.AddJSONWarnings([]byte(t.Text), []string{w})
			t.Text = string(b)
			if inBody {
				return r, sc, nil
			}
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
		return w // 上限なし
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
	if w == "" || o.MaxChars <= 0 {
		return o
	}
	o.MaxChars -= utf8.RuneCountInString(w)
	if o.MaxChars < 1 {
		o.MaxChars = 1
	}
	return o
}

// GraphOpt は答えをグラフの記述で返す指定（format）。
type GraphOpt struct {
	Format string `json:"format,omitempty"`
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
	// 書かれなければ入力の形の既定（mcpMaxChars）が入る。0 は文章と同じく切らない
	gr := graph(g.Format)
	if o.MaxChars > 0 {
		gr = render.FitGraph(gr, g.Format, o.MaxChars)
	}
	r := text(gr)
	if e != nil {
		if w := e.AnswerWarning(v); w != "" {
			r.Content = append(r.Content, &mcp.TextContent{Text: w})
		}
	}
	return r, nil, nil
}

// ProfileOpt はビルドの設定（profile）。渡すと、行を囲む #if を評価する。
// 説明は付けず、決まりは instructions に1度だけ書く（ツールの一覧は毎回の会話に載り、
// 13 のツールに同じ説明を繰り返すと、それだけで一覧の 1 割を超える）。json、max_chars、
// format も同じ。
type ProfileOpt struct {
	Defines   []string `json:"defines,omitempty"`
	Undefs    []string `json:"undefs,omitempty"`
	Config    []string `json:"config,omitempty"`
	OnlyBuilt bool     `json:"only_built,omitempty"`
	NoProfile bool     `json:"no_profile,omitempty"`
}

// ProfileMarkOpt は、行に設定での答えを添えるだけのツール（行を落とさない）の設定。
type ProfileMarkOpt struct {
	Defines   []string `json:"defines,omitempty"`
	Undefs    []string `json:"undefs,omitempty"`
	Config    []string `json:"config,omitempty"`
	NoProfile bool     `json:"no_profile,omitempty"`
}

func (p ProfileMarkOpt) spec() engine.ProfileSpec {
	return ProfileOpt{Defines: p.Defines, Undefs: p.Undefs, Config: p.Config, NoProfile: p.NoProfile}.spec()
}

func (p ProfileOpt) spec() engine.ProfileSpec {
	return engine.ProfileSpec{Defines: p.Defines, Undefs: p.Undefs, Configs: p.Config, NoDefault: p.NoProfile, OnlyBuilt: p.OnlyBuilt}
}

type JSONOpt struct {
	JSON     bool `json:"json,omitempty"`
	MaxChars int  `json:"max_chars,omitempty"`
}

type statusIn struct {
	Coverage bool `json:"coverage,omitempty" jsonschema:"also count source-like files the indexes leave out"`
	JSONOpt
}

type indexIn struct {
	Update bool   `json:"update,omitempty" jsonschema:"update the gtags index incrementally"`
	Only   string `json:"only,omitempty" jsonschema:"build only this; structure builds the map the structure tool reads"`
	JSONOpt
}

type defIn struct {
	Words []string `json:"words" jsonschema:"identifiers to resolve"`
	File  string   `json:"file,omitempty" jsonschema:"the file you are reading: definitions near it rank first"`
	Dir   string   `json:"dir,omitempty" jsonschema:"only definitions under this directory"`
	Info  bool     `json:"info,omitempty" jsonschema:"add signatures, the comment above, a #define's text"`
	Line  int      `json:"line,omitempty" jsonschema:"with file: the line of use; a parameter or local there wins"`
	JSONOpt
}

type symIn struct {
	Pattern string `json:"pattern" jsonschema:"regex over symbol names"`
	Kind    string `json:"kind,omitempty"`
	Case    bool   `json:"case,omitempty" jsonschema:"case-sensitive"`
	Limit   int    `json:"limit,omitempty"`
	Path    string `json:"path,omitempty" jsonschema:"only symbols whose path contains this"`
	JSONOpt
}

type searchIn struct {
	Pattern  string `json:"pattern" jsonschema:"literal text, or a regex with regex=true"`
	Regex    bool   `json:"regex,omitempty"`
	Word     bool   `json:"word,omitempty" jsonschema:"whole words only"`
	Case     bool   `json:"case,omitempty" jsonschema:"case-sensitive (default: only if the pattern has upper case)"`
	Glob     string `json:"glob,omitempty" jsonschema:"only files matching this glob (*.c, !test/**)"`
	Dir      string `json:"dir,omitempty"`
	Context  int    `json:"context,omitempty" jsonschema:"lines of context per hit"`
	Limit    int    `json:"limit,omitempty" jsonschema:"most hits or groups; 0 = all"`
	Offset   int    `json:"offset,omitempty" jsonschema:"skip this many hits (paging)"`
	Encoding string `json:"encoding,omitempty" jsonschema:"force an encoding (default auto)"`
	Group    string `json:"group,omitempty" jsonschema:"count every hit per function, file or directory"`
	Files    bool   `json:"files,omitempty" jsonschema:"only the files with hit counts"`
	JSONOpt
}

type refsIn struct {
	Word     string `json:"word" jsonschema:"field, global, macro, enum constant or function"`
	Assign   bool   `json:"assign,omitempty" jsonschema:"only writes (also through atomics, memcpy, writing macros)"`
	Read     bool   `json:"read,omitempty" jsonschema:"only reads"`
	Filter   string `json:"filter,omitempty" jsonschema:"applied before the cap: words ANDed, -word excludes, path:x"`
	Group    string `json:"group,omitempty" jsonschema:"count per value, func or file (two levels: value,func)"`
	Sample   *int   `json:"sample,omitempty" jsonschema:"locations per group"`
	Dir      string `json:"dir,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Type     string `json:"type,omitempty" jsonschema:"only as a member of this struct or typedef"`
	Global   bool   `json:"global,omitempty" jsonschema:"only as a variable, not as a member"`
	Receiver string `json:"receiver,omitempty" jsonschema:"only member uses through this expression (MyProc also keeps MyProc->vxid.lxid; with assign/read the written or read use is checked)"`
	Held     bool   `json:"held,omitempty" jsonschema:"mark each line with the locks held there (as locks reads them); not with group"`
	ProfileOpt
	JSONOpt
}

type callersIn struct {
	Word  string `json:"word" jsonschema:"function name (NAME@FILE for one static)"`
	Depth int    `json:"depth,omitempty" jsonschema:"levels up; each fans out"`
	Dir   string `json:"dir,omitempty"`
	Glob  string `json:"glob,omitempty"`
	Arg   int    `json:"arg,omitempty" jsonschema:"show what each call passes as this argument (1-based), counted"`
	Value string `json:"value,omitempty" jsonschema:"with arg: keep calls passing this (text, regex or same macro value)"`
	Held  bool   `json:"held,omitempty" jsonschema:"locks each caller holds at the call"`
	Group string `json:"group,omitempty" jsonschema:"count every direct call per func, file or dir instead of listing them (reads all of them, not only the first 1000 a plain list holds)"`
	GraphOpt
	ProfileOpt
	JSONOpt
}

type locksIn struct {
	Word string `json:"word,omitempty"`
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty" jsonschema:"a line in it"`
	All  bool   `json:"all,omitempty" jsonschema:"keep calls to macros made with a lock held"`
	JSONOpt
}

type calleesIn struct {
	Word    string `json:"word,omitempty"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty" jsonschema:"a line in it"`
	EndLine int    `json:"end_line,omitempty" jsonschema:"with file+line: only line..end_line"`
	Depth   int    `json:"depth,omitempty" jsonschema:"levels down"`
	All     bool   `json:"all,omitempty" jsonschema:"keep macros, types and members"`
	Preview int    `json:"preview,omitempty" jsonschema:"first N lines of each callee worth following"`
	Info    bool   `json:"info,omitempty" jsonschema:"add each followed callee's signature"`
	GraphOpt
	ProfileOpt
	JSONOpt
}

type pathIn struct {
	From  string `json:"from" jsonschema:"the outer caller"`
	To    string `json:"to" jsonschema:"the function reached"`
	Depth int    `json:"depth,omitempty" jsonschema:"most hops"`
	Dir   string `json:"dir,omitempty" jsonschema:"only through code under this directory"`
	All   bool   `json:"all,omitempty" jsonschema:"several paths differing in a function (slower)"`
	Max   int    `json:"max,omitempty" jsonschema:"with all: most paths"`
	GraphOpt
	ProfileOpt
	JSONOpt
}

type impactIn struct {
	Word  string `json:"word" jsonschema:"function, macro, variable, type or member that will change"`
	Depth int    `json:"depth,omitempty" jsonschema:"levels of callers"`
	Dir   string `json:"dir,omitempty"`
	Limit int    `json:"limit,omitempty" jsonschema:"stop after this many functions"`
	Type  string `json:"type,omitempty" jsonschema:"for a member: only as a member of this struct"`
	// Signature は呼び出し元を辿らず、シグネチャの変更で直す所を並べる
	Signature bool `json:"signature,omitempty" jsonschema:"list what a signature change must touch instead"`
	GraphOpt
	ProfileOpt
	JSONOpt
}

type impactDiffIn struct {
	Diff     string `json:"diff,omitempty" jsonschema:"unified diff text (git diff, svn diff, diff -u)"`
	DiffFile string `json:"diff_file,omitempty" jsonschema:"instead of diff: a patch file, relative to the root"`
	Depth    int    `json:"depth,omitempty" jsonschema:"levels of callers from each change"`
	Dir      string `json:"dir,omitempty"`
	ProfileOpt
	JSONOpt
}

type bodyIn struct {
	Word       string `json:"word,omitempty" jsonschema:"function name (NAME@FILE for one static)"`
	File       string `json:"file,omitempty"`
	Line       int    `json:"line,omitempty" jsonschema:"a line in it"`
	At         []int  `json:"at,omitempty" jsonschema:"only the switch cases containing these lines"`
	Containing string `json:"containing,omitempty" jsonschema:"only the switch cases mentioning this text"`
	JSONOpt
}

type raisesIn struct {
	Word  string   `json:"word,omitempty"`
	File  string   `json:"file,omitempty"`
	Line  int      `json:"line,omitempty" jsonschema:"a line in it"`
	Depth int      `json:"depth,omitempty" jsonschema:"levels of callees"`
	Level []string `json:"level,omitempty" jsonschema:"only these levels"`
	ProfileMarkOpt
	JSONOpt
}

type exitsIn struct {
	Word  string   `json:"word,omitempty"`
	File  string   `json:"file,omitempty"`
	Line  int      `json:"line,omitempty" jsonschema:"a line in it"`
	Pairs []string `json:"pairs,omitempty" jsonschema:"more acquire:release pairs (a:b, * for the same stem, a|b)"`
	ProfileMarkOpt
	JSONOpt
}

type fileIn struct {
	File string `json:"file"`
	JSONOpt
}

type readIn struct {
	File  string `json:"file"`
	Start int    `json:"start,omitempty" jsonschema:"first line (without end: 40 lines)"`
	End   int    `json:"end,omitempty" jsonschema:"last line, inclusive"`
	JSONOpt
}

type ifdefIn struct {
	File string `json:"file"`
	Line int    `json:"line"`
	ProfileMarkOpt
	JSONOpt
}

type contextIn struct {
	Word  string   `json:"word,omitempty" jsonschema:"function name (NAME@FILE for one static)"`
	Words []string `json:"words,omitempty" jsonschema:"several functions instead of word, led by the paths linking them"`
	File  string   `json:"file,omitempty" jsonschema:"with line, instead of word"`
	Line  int      `json:"line,omitempty" jsonschema:"a line in it"`
	JSONOpt
}

type stackIn struct {
	Text  string `json:"text" jsonschema:"the pasted backtrace, report, or function names one per line"`
	Order string `json:"order,omitempty" jsonschema:"inner: crashing frame first (debugger order); outer: outermost first"`
	JSONOpt
}

type logsiteIn struct {
	Text  string `json:"text" jsonschema:"a pasted log line or error message (values and prefixes may stay in), or a printf format string"`
	Dir   string `json:"dir,omitempty" jsonschema:"only sources under this directory"`
	Limit int    `json:"limit,omitempty" jsonschema:"most places to show (default 10, max 50)"`
	Group string `json:"group,omitempty" jsonschema:"dir, file or func: count the places per directory, file or function instead of listing them (when many places print the same text)"`
	JSONOpt
}

type messageIn struct {
	Name  string `json:"name" jsonschema:"the name of a message ID or error constant"`
	Dir   string `json:"dir,omitempty"`
	Limit int    `json:"limit,omitempty"`
	JSONOpt
}

type unusedIn struct {
	Scope  string `json:"scope,omitempty" jsonschema:"a directory or file (default: the whole tree)"`
	Global bool   `json:"global,omitempty" jsonschema:"judge external functions instead (no use anywhere)"`
	JSONOpt
}

type membersIn struct {
	Type   string `json:"type" jsonschema:"typedef or struct/union tag (SSL, struct file)"`
	Layout bool   `json:"layout,omitempty" jsonschema:"estimate offsets and sizes"`
	ABI    string `json:"abi,omitempty" jsonschema:"ABI for layout (default lp64)"`
	JSONOpt
}

type typeofIn struct {
	File string `json:"file"`
	Line int    `json:"line" jsonschema:"the line where the expression is used"`
	Expr string `json:"expr" jsonschema:"a variable or member chain: s, s->method, file.f_op"`
	JSONOpt
}

type targetsIn struct {
	Member string `json:"member,omitempty" jsonschema:"the function-pointer member or variable"`
	Type   string `json:"type,omitempty" jsonschema:"owner struct or typedef; needed for tables filled by position"`
	File   string `json:"file,omitempty" jsonschema:"file of an indirect call (as callees lists it)"`
	Line   int    `json:"line,omitempty" jsonschema:"line of that call"`
	Dir    string `json:"dir,omitempty" jsonschema:"only assignments under this directory"`
	JSONOpt
}

type includesIn struct {
	File  string `json:"file"`
	Depth int    `json:"depth,omitempty" jsonschema:"levels to follow"`
	GraphOpt
	JSONOpt
}

type includersIn struct {
	File    string `json:"file"`
	Depth   int    `json:"depth,omitempty" jsonschema:"levels; 0 walks until nothing new appears"`
	Sources bool   `json:"sources,omitempty" jsonschema:"list only the source files reached (counts stay for all)"`
	Dir     string `json:"dir,omitempty" jsonschema:"list only files under this directory (counts stay for all)"`
	Count   bool   `json:"count,omitempty" jsonschema:"only the numbers per level"`
	GraphOpt
	JSONOpt
}

type macroIn struct {
	Names []string `json:"names" jsonschema:"#define names"`
	ProfileMarkOpt
	JSONOpt
}

type expandIn struct {
	Expr  string            `json:"expr,omitempty" jsonschema:"the expression or statement to expand"`
	File  string            `json:"file,omitempty" jsonschema:"instead of expr: expand the statement at line"`
	Line  int               `json:"line,omitempty"`
	Steps bool              `json:"steps,omitempty" jsonschema:"show the text after each expansion"`
	Use   map[string]string `json:"use,omitempty" jsonschema:"pick one of several #defines: name -> FILE or FILE:LINE"`
	Depth int               `json:"depth,omitempty" jsonschema:"levels to expand; 0 = all"`
	Keep  []string          `json:"keep,omitempty" jsonschema:"macros to leave unexpanded"`
	ProfileMarkOpt
	JSONOpt
}

type enumIn struct {
	Name string `json:"name" jsonschema:"enum tag, typedef or one member's name"`
	ProfileMarkOpt
	JSONOpt
}

type valueIn struct {
	Value  string `json:"value" jsonschema:"decimal, 0x hex or negative, as printed"`
	Prefix string `json:"prefix,omitempty" jsonschema:"only names starting with this (SSL_R_); faster"`
	Limit  int    `json:"limit,omitempty"`
	Bits   bool   `json:"bits,omitempty" jsonschema:"read it as flags: the single-bit constants making it up"`
	ProfileMarkOpt
	JSONOpt
}

type statesIn struct {
	Var  string `json:"var" jsonschema:"state variable without the struct prefix (hand_state)"`
	Dir  string `json:"dir,omitempty"`
	Glob string `json:"glob,omitempty"`
	Type string `json:"type,omitempty" jsonschema:"it is a member of this struct or typedef"`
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
	Scope string `json:"scope,omitempty" jsonschema:"where the variables are declared (default: the whole tree)"`
	ProfileMarkOpt
	JSONOpt
}

type hubsIn struct {
	Scope   string `json:"scope,omitempty" jsonschema:"a directory or file (default: the whole tree)"`
	Headers bool   `json:"headers,omitempty" jsonschema:"rank headers by how many sources include them"`
	Top     int    `json:"top,omitempty" jsonschema:"rows per list"`
	JSONOpt
}

type structureIn struct {
	Focus string `json:"focus,omitempty" jsonschema:"one part of the tree (ssl/record); omit for the whole tree"`
	Top   int    `json:"top,omitempty" jsonschema:"rows per list (default 40 edges, 100 symbols)"`
	Depth int    `json:"depth,omitempty" jsonschema:"fold the whole-tree map at this depth (0 automatic); not with focus"`
	Files bool   `json:"files,omitempty" jsonschema:"with focus: its files one by one"`
	From  string `json:"from,omitempty" jsonschema:"with to: one from>to edge's left label; lists the symbols making it up (same focus/files/depth as before)"`
	To    string `json:"to,omitempty" jsonschema:"the edge's right label"`
	JSONOpt
}

func register(s *mcp.Server, e *engine.Engine) {
	reg := newRegistry()
	s.AddReceivingMiddleware(annotateTools, toolCalls(reg, e))
	addTool(s, reg, &mcp.Tool{Meta: alwaysLoad, Name: "status", Description: "Root, index presence and freshness, installed tools, what to do next. Call it when an answer warns about the index or comes back empty."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in statusIn) (*mcp.CallToolResult, any, error) {
			r := e.Status()
			if in.Coverage {
				cov := e.IndexCoverage(ctx)
				r.Coverage = &cov
			}
			return out(in.JSONOpt, r, func() string { return render.Status(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "index", Description: "Build the gtags and ctags indexes (update=true: incremental; only: one of them, or structure for the structure map). Old indexes answer meanwhile. Sends progress; opens a progress window on the user's screen."},
		func(ctx context.Context, req *mcp.CallToolRequest, in indexIn) (*mcp.CallToolResult, any, error) {
			if in.Only == "structure" {
				return buildStructure(ctx, req, e, in.JSONOpt)
			}
			if in.Only != "" && in.Only != "gtags" && in.Only != "ctags" {
				return nil, nil, errors.New("only must be gtags, ctags or structure (or omitted for both indexes)")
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

	addTool(s, reg, &mcp.Tool{Meta: alwaysLoad, Name: "def", Description: "Where identifiers are defined; the first hit is usually the implementation. Pass several words at once; info=true adds signatures and comments. Half-known names: sym."},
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

	addTool(s, reg, &mcp.Tool{Name: "sym", Description: "Symbols whose names match a regex. Use it when you do not know the exact identifier."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in symIn) (*mcp.CallToolResult, any, error) {
			r, err := e.SymbolSearch(ctx, in.Pattern, in.Kind, in.Case, in.Limit, in.Path)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.SymbolSearch(r) })
		})

	addTool(s, reg, &mcp.Tool{Meta: alwaysLoad, Name: "search", Description: "Text search (decodes SJIS/EUC-JP); each C hit names its function and #if. group counts every hit; files=true lists files. Log text: logsite. Writes to a variable: refs assign=true."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, any, error) {
			// limit 0 は CLI と同じく「全部」（書かなければ既定の 100 が入る）
			o := engine.SearchOptions{
				Pattern: in.Pattern, Dir: in.Dir, Glob: in.Glob, Case: in.Case, Word: in.Word,
				Regex: in.Regex, Encoding: in.Encoding, Context: in.Context, Limit: in.Limit, Offset: in.Offset,
			}
			if in.Group != "" || in.Files {
				by := in.Group
				if in.Files {
					by = "file"
				}
				r, err := e.SearchGroups(ctx, o, by, in.Limit, !in.Files)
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

	addTool(s, reg, &mcp.Tool{Name: "refs", Description: "Every use of a field, global, macro or enum constant (callers cannot see these). assign=true writes, read=true reads. Who sets a flag: assign=true filter=FLAG group=func sample=0."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in refsIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			o := engine.RefOptions{Word: in.Word, Dir: in.Dir, Limit: in.Limit, Assign: in.Assign, Read: in.Read, Filter: in.Filter, Group: in.Group, Sample: 1, Type: in.Type, Global: in.Global, Receiver: in.Receiver, Held: in.Held}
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

	addTool(s, reg, &mcp.Tool{Meta: alwaysLoad, Name: "callers", Description: "Who calls a function, walking up (start at depth 1). Rows show the call text; pointer-table, registration, define, teardown and grammar rows are not walked further. How A reaches B: path."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in callersIn) (*mcp.CallToolResult, any, error) {
			ctx, err := e.WithProfile(ctx, in.ProfileOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.CallersWith(ctx, engine.CallersOptions{Word: in.Word, Dir: in.Dir, Glob: in.Glob, Depth: in.Depth, Arg: in.Arg, Value: in.Value, Held: in.Held, All: in.Group != ""})
			if err != nil {
				return nil, nil, err
			}
			if err := render.CheckCallersGroup(in.Group); err != nil {
				return nil, nil, err
			}
			// 索引が無いと文字の走査だけで探すので、空や一部の答えになりうることを言う
			if !search.GtagsIndexed(e.Root) && !strings.Contains(r.Hint, "index") {
				r.Hint = joinHint(r.Hint, "no gtags index: callers were found by a text scan only, so some may be missing; build it with `ctrail index`")
			}
			return outGraph(e, in.JSONOpt, in.GraphOpt, r, func() string { return render.CallersBy(r, in.Group) }, func(f string) string { return render.CallersGraph(r, f) })
		})

	addTool(s, reg, &mcp.Tool{Name: "locks", Description: "Locks in one function: acquires and releases, locks held at each call, returns leaving a lock held. A heuristic: report findings as candidates. Locks held at each call of F: callers held=true."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in locksIn) (*mcp.CallToolResult, any, error) {
			r, err := e.LocksWith(ctx, engine.LocksOptions{Word: in.Word, File: in.File, Line: in.Line, All: in.All})
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Locks(r) })
		})

	addTool(s, reg, &mcp.Tool{Meta: alwaysLoad, Name: "callees", Description: "What a function calls, each with its likely definition and how sure; * marks callees worth following; pointer calls are listed with their known targets. First look: context."},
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

	addTool(s, reg, &mcp.Tool{Name: "path", Description: "One call path from one function down to another (from=to: recursion). found=false means none seen, not unreachable; the answer says where it could not go on. all=true: several paths."},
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

	addTool(s, reg, &mcp.Tool{Name: "impact", Description: "What a change to a function, macro, variable, type or member can reach: users, their callers level by level, entry points. signature=true: what a signature change must touch."},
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

	addTool(s, reg, &mcp.Tool{Name: "impact_diff", Description: "What a patch can reach: what its changed lines touch, then impact from each, merged. Pass diff_file (a patch file, not pasted) or diff (the text)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in impactDiffIn) (*mcp.CallToolResult, any, error) {
			diff, err := diffText(e, in)
			if err != nil {
				return nil, nil, err
			}
			ctx, err = e.WithProfile(ctx, in.ProfileOpt.spec())
			if err != nil {
				return nil, nil, err
			}
			r, err := e.DiffImpact(ctx, engine.DiffImpactOptions{Diff: diff, Depth: in.Depth, Dir: in.Dir})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.DiffImpact(r) })
		})

	addTool(s, reg, &mcp.Tool{Meta: alwaysLoad, Name: "body", Description: "A function's whole body with line numbers (word, or file+line for one of several); at or containing keep only some switch cases. First look: context. Any lines: read."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bodyIn) (*mcp.CallToolResult, any, error) {
			r, err := e.FuncBody(ctx, engine.BodyOptions{Word: in.Word, File: in.File, Line: in.Line, At: in.At, Containing: in.Containing})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Body(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "raises", Description: "Error and abort sites a function can reach (its body and callees depth levels down), grouped by level, each with its call chain and condition. A heuristic; a few calls through function pointers are followed to their targets (the hop says through ->m), the rest are listed in the hint; likely callees are read first."},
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

	addTool(s, reg, &mcp.Tool{Name: "exits", Description: "Error and cleanup paths of one function: returns and gotos with conditions, code under each label, acquires a path may leave without the release (add pairs). A heuristic."},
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

	addTool(s, reg, &mcp.Tool{Name: "symbols", Description: "The functions in one file with their line ranges; then body, instead of reading the file."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in fileIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Symbols(in.File)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Symbols(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "read", Description: "Lines of a file, decoding SJIS/EUC-JP. Pass start (and end) on large files. One function: body."},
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

	addTool(s, reg, &mcp.Tool{Name: "ifdef", Description: "The #if blocks around a line, outermost first; evaluated only with a build profile (active, inactive or unknown). In a Kbuild tree it also lists the Makefile lines that decide whether the whole file is built."},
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

	addTool(s, reg, &mcp.Tool{Name: "states", Description: "A state variable as a transition table: from each state, the states it moves to, where, and under which case or if."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in statesIn) (*mcp.CallToolResult, any, error) {
			r, err := e.StatesOf(ctx, in.Var, in.Type, in.Dir, in.Glob)
			if err != nil {
				return nil, nil, err
			}
			return outGraph(e, in.JSONOpt, in.GraphOpt, r, func() string { return render.States(r) }, func(f string) string { return render.StatesGraph(r, f) })
		})

	addTool(s, reg, &mcp.Tool{Meta: alwaysLoad, Name: "context", Description: "Start here for a function: signature, comment, body (long ones keep the key lines), calls worth following, pointer-call targets and callers with conditions. words=[A,B]: several, led by the paths linking them."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in contextIn) (*mcp.CallToolResult, any, error) {
			if in.Word == "" && len(in.Words) == 0 && (in.File == "" || in.Line == 0) {
				return nil, nil, errors.New("pass word (a function name), words (several), or file and line (a line inside the function)")
			}
			if len(in.Words) > 0 {
				r, err := e.ContextMany(ctx, in.Words)
				if err != nil {
					return nil, nil, err
				}
				// 上限は関数ごとに割る（後ろから切ると、後の関数がまるごと消える）。0 は切らない
				max := in.MaxChars
				if max > 0 {
					max -= utf8.RuneCountInString(e.StaleWarning())
				}
				return outIndexed(e, in.JSONOpt, r, func() string { return render.ContextManyFit(r, max) })
			}
			r, err := e.Context(ctx, in.Word, in.File, in.Line)
			if err != nil {
				return nil, nil, err
			}
			// 上限は部分ごとに割る（本体から縮め、呼び出し先・呼び出し元を残す）。0 は切らない
			max := in.MaxChars
			if max > 0 {
				max -= utf8.RuneCountInString(e.StaleWarning())
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.ContextFit(r, max) })
		})

	addTool(s, reg, &mcp.Tool{Name: "logsite", Description: "From a pasted log line or error message (values may stay in) to the source lines printing it, ranked by how much of the format matches. Use it before search for log text."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in logsiteIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Logsite(ctx, engine.LogsiteOptions{Text: in.Text, Dir: in.Dir, Limit: in.Limit, Group: in.Group})
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Logsite(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "message", Description: "From a message ID or error constant to its value, its text in resource and language files (.rc, .mc, .resx, .properties), and the lines that pass, set, return or compare it."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in messageIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Message(ctx, engine.MessageOptions{Name: in.Name, Dir: in.Dir, Limit: in.Limit})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Message(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "stack", Description: "From a pasted backtrace or crash dump (gdb, sanitizers, oops, WinDbg, or names) to each frame's definition, checking each hop against the call graph: direct, through a macro, through a function pointer (also one passed by name or registered at run time), or across 1-2 inlined functions; NOT SEEN means none of these was found. next: names the frame to read first."},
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

	addTool(s, reg, &mcp.Tool{Name: "unused", Description: "Static functions with no use seen (global=true: external ones). maybe rows carry a reason; a row without maybe means no use was seen, not that deleting it is proven safe."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in unusedIn) (*mcp.CallToolResult, any, error) {
			r, err := e.UnusedWith(ctx, in.Scope, in.Global)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Unused(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "cycles", Description: "Recursion under a scope (direct calls only), each loop with its call lines; includes=true: #include cycles."},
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

	addTool(s, reg, &mcp.Tool{Name: "hooks", Description: "Function-pointer variables declared under a scope: declaration, calls through each, values set and saved previous values, over the whole tree."},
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

	addTool(s, reg, &mcp.Tool{Name: "hubs", Description: "Functions with the most callers and callees under a scope (headers=true: most-included headers). A place to start reading."},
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

	addTool(s, reg, &mcp.Tool{Name: "members", Description: "Members of a struct or union in order, with types, #if, bit widths, array sizes; fp marks function pointers (see targets). layout=true estimates offsets."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in membersIn) (*mcp.CallToolResult, any, error) {
			r, err := e.MembersWith(ctx, engine.MembersOptions{Type: in.Type, Layout: in.Layout, ABI: in.ABI})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Members(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "typeof", Description: "The struct type of a variable or member chain (s->method) at a line. Casts and void pointers stop it."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in typeofIn) (*mcp.CallToolResult, any, error) {
			r, err := e.TypeOf(ctx, in.File, in.Line, in.Expr)
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.TypeOf(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "targets", Description: "Which functions a call through a function-pointer member or variable can reach. Pass file+line of an indirect call (from callees), member+type, or the variable name."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in targetsIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Targets(ctx, engine.TargetsOptions{Member: in.Member, Struct: in.Type, File: in.File, Line: in.Line, Dir: in.Dir})
			if err != nil {
				return nil, nil, err
			}
			return outIndexed(e, in.JSONOpt, r, func() string { return render.Targets(r) })
		})

	addTool(s, reg, &mcp.Tool{Name: "includes", Description: "The files a file #includes, level by level (#if not evaluated). What a header change reaches: includers."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in includesIn) (*mcp.CallToolResult, any, error) {
			r, err := e.Includes(ctx, in.File, in.Depth)
			if err != nil {
				return nil, nil, err
			}
			return outGraph(nil, in.JSONOpt, in.GraphOpt, r, func() string { return render.Includes(r) }, func(f string) string { return render.IncludesGraph(r, f) })
		})

	addTool(s, reg, &mcp.Tool{Name: "includers", Description: "The files that #include a file, level by level, up to the source files a header change reaches."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in includersIn) (*mcp.CallToolResult, any, error) {
			r, err := e.IncludersWith(ctx, engine.IncludersOptions{File: in.File, Depth: in.Depth, Sources: in.Sources, Dir: in.Dir, Count: in.Count})
			if err != nil {
				return nil, nil, err
			}
			return outGraph(nil, in.JSONOpt, in.GraphOpt, r, func() string { return render.Includes(r) }, func(f string) string { return render.IncludesGraph(r, f) })
		})

	addTool(s, reg, &mcp.Tool{Name: "macro", Description: "The integer value of #define macros, following macros and arithmetic; several #if branches are flagged unless a build profile decides. A whole expression: expand."},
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

	addTool(s, reg, &mcp.Tool{Name: "expand", Description: "Expand the macros of an expression or statement (expr, or file+line) as the preprocessor would; steps=true shows each step."},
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

	addTool(s, reg, &mcp.Tool{Name: "enum", Description: "Members of an enum with computed values, #if and comments (pass the tag, typedef or a member). Which constant a number is: value."},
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

	addTool(s, reg, &mcp.Tool{Name: "value", Description: "Which enum members and #defines equal a number from a log or debugger; prefix keeps one family; bits=true reads it as flags."},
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

	addTool(s, reg, &mcp.Tool{Name: "structure", Description: "Which parts of the tree reference which (from gtags; pointer calls not seen). focus: one part's entries and dependencies. from+to: the symbols of one edge. Build it with index only=structure."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in structureIn) (*mcp.CallToolResult, any, error) {
			o := engine.StructureOptions{Focus: in.Focus, Top: in.Top, Depth: in.Depth, Files: in.Files, From: in.From, To: in.To}
			if err := engine.CheckStructureOptions(o); err != nil {
				return nil, nil, err
			}
			r, err := e.StructureWith(ctx, o)
			if err != nil {
				return nil, nil, err
			}
			return out(in.JSONOpt, r, func() string { return render.Structure(r) })
		})
}

// buildStructure は index only=structure の本体。参照マップを作り、進み具合を知らせる。
// structure ツールが読むだけになるよう、作るのはこちらに分けてある（読むだけの印を付けられる）。
func buildStructure(ctx context.Context, req *mcp.CallToolRequest, e *engine.Engine, o JSONOpt) (*mcp.CallToolResult, any, error) {
	start := time.Now()
	var progress func(string)
	if req != nil && req.Params != nil && req.Session != nil {
		if token := req.Params.GetProgressToken(); token != nil {
			seq := 0
			progress = func(s string) {
				seq++
				_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: token, Progress: float64(seq), Message: s})
			}
		}
	}
	if err := e.BuildStructure(ctx, progress); err != nil {
		return nil, nil, err
	}
	v := map[string]any{"built": "structure", "elapsed": time.Since(start).Round(time.Millisecond).String()}
	return out(o, v, func() string {
		return "structure map built in " + v["elapsed"].(string) + "; ask the structure tool now\n"
	})
}

// diffText は impact_diff の差分の文を返す。diff_file はルートからの相対（または絶対）で、
// ルートの下のふつうのファイルに限る。
func diffText(e *engine.Engine, in impactDiffIn) (string, error) {
	switch {
	case in.Diff != "" && in.DiffFile != "":
		return "", errors.New("pass diff or diff_file, not both")
	case in.DiffFile != "":
		return readDiffFile(e, in.DiffFile)
	case in.Diff == "":
		return "", errors.New("pass diff (the text of a unified diff) or diff_file (a patch file under the root)")
	}
	return in.Diff, nil
}

func joinHint(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
