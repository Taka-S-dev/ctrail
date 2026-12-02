// Package render turns engine results into short plain text: what an agent
// reads first. The CLI prints it, and the MCP server returns the same text, so
// one description of the output fits both.
package render

import (
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// maxRows は1つの一覧に並べる行数の上限。超えた分は件数（と、できればどこにあるか）を言う。
const maxRows = 80

type buf struct{ strings.Builder }

func (b *buf) line(format string, a ...any) {
	fmt.Fprintf(&b.Builder, format, a...)
	b.WriteByte('\n')
}

// cond は一覧の行に添える #if の条件。どこでも設定されないフラグは添えて言う。
func cond(c *engine.Cond) string {
	if c == nil || (len(c.If) == 0 && c.Built == "") {
		return ""
	}
	s := ""
	if len(c.If) > 0 {
		s = "  [#if " + strings.Join(c.If, " && ") + "]"
	}
	if len(c.Build) > 0 && c.AnswerRepeat && len(c.Unset) == 0 && len(c.Configured) == 0 {
		return "  [file gate and profile answer as above]"
	}
	if len(c.Build) > 0 && c.BuildRepeat {
		s += "  [file gate as above]"
	} else if len(c.Build) > 0 {
		s += "  [file built only with " + strings.Join(c.Build, " && ") + "]"
	}
	by := strings.Join(c.By, ", ")
	switch c.Built {
	case "no":
		return s + " (compiled out by the profile: " + by + ")"
	case "yes":
		return s + " (built by the profile: " + by + ")"
	case "unknown":
		s += " (profile does not decide: " + by + ")"
	}
	if len(c.Unset) > 0 {
		what := strings.Join(c.Unset, ", ") + " defined nowhere in the tree"
		if len(c.ConfigGap) > 0 {
			// Kconfig が欠けた一部だけのツリー: 定義する Kconfig が無いだけかもしれない
			what = strings.Join(c.Unset, ", ") + " not defined in the tree (the config may be missing: " + gapText(c.ConfigGap) + ")"
		}
		switch c.Likely {
		case "off":
			what = "likely compiled out: " + what
		case "on":
			what = "likely compiled in: " + what
		}
		s += " (" + what + ")"
	}
	if len(c.Configured) > 0 {
		s += " (set by configure, not decided here: " + strings.Join(c.Configured, ", ") + ")"
	}
	return s
}

// gapText は欠けている Kconfig のファイルを短く言う（3 つまで）。
func gapText(gap []string) string {
	if len(gap) <= 3 {
		return strings.Join(gap, ", ") + " absent"
	}
	return strings.Join(gap[:3], ", ") + " and " + strconv.Itoa(len(gap)-3) + " more Kconfig files absent"
}

// when は一覧の行に添える、実行のときの条件。
func when(w []string) string {
	if len(w) == 0 {
		return ""
	}
	return "  [when " + strings.Join(w, "; ") + "]"
}

// whenPrev は、並んだ行の [when] で、前の行と同じ頭の条件を繰り返さないための覚え。
// 前の行の条件をそのまま頭に持つ行は `[when <as 6216>; 足した条件]` と書く（3 つ以上
// 同じときだけ。短い並びはそのまま）。
type whenPrev struct {
	line int
	w    []string
}

func (p *whenPrev) next(line int, w []string) string {
	k := 0
	for k < len(w) && k < len(p.w) && w[k] == p.w[k] {
		k++
	}
	out := when(w)
	if k >= 3 {
		head := "<as " + strconv.Itoa(p.line) + ">"
		if k < len(p.w) {
			head = "<first " + strconv.Itoa(k) + " of " + strconv.Itoa(p.line) + ">"
		}
		out = "  [when " + strings.Join(append([]string{head}, w[k:]...), "; ") + "]"
	}
	if len(w) > 0 {
		p.line, p.w = line, w
	}
	return out
}

// held は呼び出しの行で持っているロック（? は一部の道でだけ）。
func held(h []string) string {
	if len(h) == 0 {
		return "  [held: none seen]"
	}
	return "  [held: " + strings.Join(h, ", ") + "]"
}

func (b *buf) hint(h string) {
	if h != "" {
		b.line("hint: %s", h)
	}
}

func (b *buf) more(shown, total int) {
	if total > shown {
		b.line("  ... %d more not shown (narrow the question)", total-shown)
	}
}

func loc(file string, line int) string {
	if line <= 0 {
		return file
	}
	return file + ":" + strconv.Itoa(line)
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// freshnessText は索引の鮮度の表示。確かめられなかったときは fresh と書かない。
func freshnessText(f string) string {
	switch f {
	case "stale":
		return "STALE (sources are newer than the index)"
	case "fresh":
		return "fresh"
	default:
		return "freshness unknown"
	}
}

// Status は索引の状態。
func Status(s engine.Status) string {
	var b buf
	b.line("root: %s", s.Root)
	switch {
	case !s.Gtags.Installed:
		b.line("gtags   not installed")
	case !s.Gtags.Indexed:
		b.line("gtags   installed, no index")
	default:
		b.line("gtags   indexed %s, %s", s.Gtags.BuiltAgo, freshnessText(s.Gtags.Freshness))
	}
	switch {
	case s.Ctags.Bin == "":
		b.line("ctags   not installed")
	default:
		flavor := "Universal Ctags"
		if !s.Ctags.Universal {
			flavor = "not Universal Ctags"
		}
		if s.Ctags.Indexed {
			b.line("ctags   indexed %s, %s (%s: %s)", s.Ctags.BuiltAgo, freshnessText(s.Ctags.Freshness), flavor, s.Ctags.Bin)
		} else {
			b.line("ctags   no index (%s: %s)", flavor, s.Ctags.Bin)
		}
	}
	if s.Rg {
		b.line("rg      ok")
	} else {
		b.line("rg      not found")
	}
	switch {
	case s.RefMap.Built && s.RefMap.Stale:
		b.line("map     built, older than the index")
	case s.RefMap.Built:
		b.line("map     built")
	default:
		b.line("map     not built")
	}
	switch inc := s.Include; {
	case inc.Err != "":
		b.line("include %s could not be read (%s); same-named headers are picked by nearness (guessed)", inc.File, inc.Err)
	case len(inc.Dirs) > 0:
		b.line("include %s (from %s)", strings.Join(inc.Dirs, ", "), inc.Source)
	default:
		b.line("include order not known; same-named headers are picked by nearness (guessed); set \"include\" in .ctrail/config.json or add compile_commands.json")
	}
	if n := len(s.Include.Defines) + len(s.Include.Undefs); n > 0 {
		b.line("profile %d -D/-U from %s are the default build profile", n, s.Include.File)
	}
	for _, p := range s.Config {
		b.line("config  %s", p)
	}
	if len(s.Exclude) > 0 {
		b.line("exclude %s", strings.Join(s.Exclude, ", "))
	}
	statusExtras(&b, s)
	for _, h := range s.Hints {
		b.line("- %s", h)
	}
	return b.String()
}

func Index(r engine.IndexResult) string {
	var b buf
	if f := r.Files; f != nil {
		b.line("files  %d C/C++ source file(s) and %d header(s) under the root", f.Sources, f.Headers)
	}
	for _, s := range r.Steps {
		status := "ok"
		if !s.OK {
			status = "FAILED"
		}
		if s.Message != "" {
			b.line("%-6s %s (%ds): %s", s.Index, status, s.Seconds, s.Message)
		} else {
			b.line("%-6s %s (%ds)", s.Index, status, s.Seconds)
		}
	}
	if f := r.Files; f != nil && f.Sources+f.Headers == 0 {
		b.line("warning: no C/C++ files under the root, so the indexes are empty; is this the right folder? (pass --root DIR)")
	}
	return b.String()
}

// IndexProgress は索引づくりの進み具合を 1 行にする。ps は索引ごとの最新の知らせ
// （gtags、ctags の順）。例: "gtags 1,204/~5,310 files (22%) · ctags building · 0:41"
func IndexProgress(ps []engine.IndexProgress) string { return indexProgress(ps, false) }

// IndexProgressBar は IndexProgress に、全体の数が分かる索引の棒グラフを付けたもの（人が
// 端末で見る 1 行。例: "gtags [██████░░░░░░░░░░░░░░] 31% 1,204/~3,900 files · ..."）。
func IndexProgressBar(ps []engine.IndexProgress) string { return indexProgress(ps, true) }

// progressBarWidth は棒グラフの文字数。
const progressBarWidth = 20

func indexProgress(ps []engine.IndexProgress, bar bool) string {
	if len(ps) == 0 {
		return "starting · 0:00"
	}
	var parts []string
	var longest time.Duration
	for _, p := range ps {
		s := p.Index + " " + p.Phase
		switch {
		case bar && p.Total > 0 && !p.Final:
			approx := ""
			if p.Approx {
				approx = "~"
			}
			pct := percent(p.Done, p.Total, p.Approx)
			fill := pct * progressBarWidth / 100
			s = fmt.Sprintf("%s [%s%s] %d%% %s/%s%s files", p.Index, strings.Repeat("█", fill), strings.Repeat("░", progressBarWidth-fill), pct, groupDigits(p.Done), approx, groupDigits(p.Total))
		case p.Total > 0:
			approx := ""
			if p.Approx {
				approx = "~"
			}
			s = fmt.Sprintf("%s %s/%s%s files (%d%%)", s, groupDigits(p.Done), approx, groupDigits(p.Total), percent(p.Done, p.Total, p.Approx && !p.Final))
		case p.Done > 0:
			s = fmt.Sprintf("%s %s files", s, groupDigits(p.Done))
		}
		parts = append(parts, s)
		if p.Elapsed > longest {
			longest = p.Elapsed
		}
	}
	return fmt.Sprintf("%s · %d:%02d", strings.Join(parts, " · "), int(longest.Minutes()), int(longest.Seconds())%60)
}

// percent は done/total の割合。見積もりの間は 99% で止める（100% は終わってから）。
func percent(done, total int, capped bool) int {
	n := done * 100 / total
	if n > 100 {
		n = 100
	}
	if capped && n > 99 {
		n = 99
	}
	return n
}

func groupDigits(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func Definitions(rs []engine.DefResult) string {
	var b buf
	for i, r := range rs {
		if i > 0 {
			b.line("")
		}
		writeDef(&b, r)
	}
	return b.String()
}

func Definition(r engine.DefResult) string {
	var b buf
	writeDef(&b, r)
	return b.String()
}

func writeDef(b *buf, r engine.DefResult) {
	if len(r.Hits) == 0 {
		b.line("%s: no definition", r.Word)
		b.hint(r.Hint)
		return
	}
	b.line("%s (%s, %d)", r.Word, r.Engine, len(r.Hits))
	for i, h := range r.Hits {
		if i == maxRows {
			b.more(i, len(r.Hits))
			break
		}
		flags := ""
		if h.Near {
			flags += " near"
		}
		if h.Trivial {
			flags += " trivial"
		}
		if h.Healed {
			flags += " healed"
		}
		if h.Moved {
			flags += " moved?"
		}
		b.line("  %s  %s%s  %s", loc(h.File, h.Line), h.Kind, flags, clip(h.Text, 120))
		if h.Sig != "" && h.Sig != strings.TrimSpace(h.Text) {
			b.line("      %s", h.Sig)
		}
		if h.Doc != "" {
			b.line("      // %s", h.Doc)
		}
	}
	b.hint(r.Hint)
}

func SymbolSearch(r engine.SymbolSearchResult) string {
	var b buf
	if len(r.Symbols) == 0 {
		b.line("no symbol matches /%s/", r.Pattern)
		b.hint(r.Hint)
		return b.String()
	}
	more := ""
	if r.Truncated {
		more = ", more exist: narrow the pattern or pass --kind"
	}
	b.line("symbols matching /%s/: %d%s", r.Pattern, len(r.Symbols), more)
	for _, s := range r.Symbols {
		b.line("  %s  %s  %s  %s", s.Name, s.Kind, loc(s.File, s.Line), clip(s.Text, 100))
	}
	b.hint(r.Hint)
	return b.String()
}

func Search(r engine.SearchResult) string {
	var b buf
	if len(r.Hits) == 0 {
		b.line("no match for %q", r.Pattern)
		b.hint(r.Hint)
		return b.String()
	}
	funcs := map[string]bool{}
	for _, h := range r.Hits {
		if h.Func != "" {
			funcs[h.File+"\x00"+h.Func] = true
		}
	}
	head := fmt.Sprintf("%d hit(s) for %q", len(r.Hits), r.Pattern)
	if len(funcs) > 0 {
		head += fmt.Sprintf(" in %d function(s)", len(funcs))
	}
	if r.HasMore {
		head += fmt.Sprintf("; more from --offset %d", r.NextOffset)
	}
	b.line("%s", head)
	// 行の数は --limit（エンジンが取る数）で決まる。ここでさらに切ると --limit 0（全部）が
	// 全部にならない。長すぎれば --max-chars が切り、どこに残りがあるかを言う
	for _, h := range r.Hits {
		where := ""
		if h.Func != "" {
			where = fmt.Sprintf(" [%s@%d]", h.Func, h.FuncAt)
		}
		if h.Encoding != "" {
			where += " (read as " + h.Encoding + ")"
		}
		b.line("  %s%s  %s", loc(h.File, h.Line), where, clip(h.Text, 140))
		if len(h.Ifdef) > 0 {
			b.line("      under %s", strings.Join(h.Ifdef, " > "))
		}
		for _, c := range h.Context {
			if c.IsMatch {
				continue // the hit itself is the line above
			}
			b.line("     %6d  %s", c.Line, strings.TrimRight(c.Text, "\r\n"))
		}
	}
	return b.String()
}

func References(r engine.RefResult) string {
	var b buf
	row := func(x engine.Ref) {
		fn := ""
		if x.Func != "" {
			fn = " [" + x.Func + "]"
		}
		as := ""
		if x.As != "" {
			as = "  [as " + strings.ReplaceAll(x.As, ",", " and ") + "]"
		}
		if x.Access != "" && x.Access != "read" {
			// 読むだけの行には付けない。書きもする行（x++）とアドレスを取る行（&x）だけ
			as += "  [" + strings.ReplaceAll(strings.Replace(x.Access, "addr", "address taken", 1), ",", " and ") + "]"
		}
		if x.Via != "" {
			as += "  [via " + x.Via + "]"
		}
		if r.Held && x.Held != nil {
			as += held(x.Held)
		}
		b.line("  %s%s  %s%s%s%s", loc(x.File, x.Line), fn, clip(x.Text, 140), as, when(x.When), cond(x.Cond))
	}
	// tail は一覧の外に置いた行（書くかもしれない行、型が分からない行）と、その数
	tail := func() {
		if r.MayWriteTotal > 0 {
			n := strconv.Itoa(r.MayWriteTotal)
			if r.MayWriteTotal > len(r.MayWrite) {
				n = strconv.Itoa(len(r.MayWrite)) + " of " + n
			}
			b.line("address taken or passed by name (may write, not counted above): %s", n)
			for _, x := range r.MayWrite {
				row(x)
			}
		}
		if r.Unsure > 0 {
			shown := ""
			if len(r.Maybe) > 0 && r.Unsure > len(r.Maybe) {
				shown = fmt.Sprintf(" (showing %d)", len(r.Maybe))
			}
			b.line("maybe: %d use(s) of .%s whose type is not known (the receiver could not be followed, or the member name is passed to a macro); may be struct %s, not counted above%s", r.Unsure, r.Word, r.Struct, shown)
			for _, x := range r.Maybe {
				row(x)
			}
		}
	}
	if len(r.Refs) == 0 {
		b.line("%s: no references", r.Word)
		tail()
		b.hint(r.Hint)
		b.hint(engine.ProfileHint(r.CompiledOut))
		return b.String()
	}
	of := r.Word
	if r.Struct != "" {
		of = "struct " + r.Struct + " ." + r.Word
	} else if r.Global {
		of = "variable " + r.Word
	}
	if r.Receiver != "" {
		of += " through " + r.Receiver
	}
	count := strconv.Itoa(len(r.Refs))
	switch {
	case r.Total > len(r.Refs):
		count += " of " + strconv.Itoa(r.Total)
	case r.Truncated:
		// 上限で止めて、全部の数は数えていない（見せた数を全部と読ませない）
		count += " shown; more exist (the total was not counted)"
	}
	if r.Read {
		of = "reads of " + of
	} else {
		of = "refs of " + of
	}
	b.line("%s (%s): %s", of, r.Engine, count)
	for _, x := range r.Refs {
		row(x)
	}
	tail()
	b.hint(r.Hint)
	b.hint(engine.ProfileHint(r.CompiledOut))
	return b.String()
}

func GroupedReferences(r engine.RefGroupResult) string {
	var b buf
	capped := ""
	if r.Truncated {
		capped = " (capped while counting: a sample, not every hit)"
	}
	of := r.Word
	if r.Struct != "" {
		of = "struct " + r.Struct + " ." + r.Word
	} else if r.Global {
		of = "variable " + r.Word
	}
	if r.Receiver != "" {
		of += " through " + r.Receiver
	}
	verb := "refs"
	if r.Read {
		verb = "reads"
	}
	b.line("%s of %s by %s: %d in %d group(s)%s", verb, of, strings.Join(r.Group, ","), r.Total, len(r.Groups), capped)
	for i, g := range r.Groups {
		if i == maxRows {
			b.more(i, len(r.Groups))
			break
		}
		key := g.Key
		if key == "" {
			key = "(none)"
		}
		sample := ""
		if len(g.Sample) > 0 {
			sample = "  " + strings.Join(g.Sample, ", ")
		}
		b.line("  %s  %d%s", key, g.Count, sample)
		for _, s := range g.Sub {
			nums := make([]string, len(s.Lines))
			for i, n := range s.Lines {
				nums[i] = strconv.Itoa(n)
			}
			where := s.File
			if where == "" {
				where = "(several files)"
			}
			b.line("    %s  %s: %s", s.Key, where, strings.Join(nums, ","))
		}
	}
	if r.MayWrite > 0 {
		b.line("not counted: %d line(s) that take the address of %s or pass it by name to a call that may write it; `refs %s --assign` lists them", r.MayWrite, r.Word, r.Word)
	}
	if r.Unsure > 0 {
		b.line("not counted: %d use(s) whose type is not known (maybe struct %s); `refs %s --type %s` lists them", r.Unsure, r.Struct, r.Word, r.Struct)
	}
	return b.String()
}

func Callers(r engine.CallersResult) string {
	var b buf
	dropped := func() {
		if r.Dropped > 0 {
			b.line("left out %d call(s) that reach another definition of the same name (a static function in another file)", r.Dropped)
		}
		if r.MacroCut {
			b.line("wrapper macros calling %s were not all checked (time limit); `refs %s` lists every use", r.Word, r.Word)
		}
		if r.Unsure > 0 {
			b.line("%d call(s) through the same member name could not be typed and were left out; `targets` or `search` can check them", r.Unsure)
		}
		for _, x := range r.Exported {
			b.line("exported by %s at %s (not a call; not listed)", x.Macro, loc(x.File, x.Line))
		}
	}
	if len(r.Callers) == 0 && r.Unknown {
		b.line("%s: no symbol of that name", r.Word)
		b.hint(r.Hint)
		b.hint(engine.ProfileHint(r.CompiledOut))
		return b.String()
	}
	if len(r.Callers) == 0 {
		b.line("%s: no callers found (%s)", r.Word, r.Engine)
		b.line("  calls through function pointers or macros are not visible; try `refs %s`", r.Word)
		dropped()
		b.hint(r.Hint)
		b.hint(engine.ProfileHint(r.CompiledOut))
		return b.String()
	}
	// 見出しに数を書く（切られても、何件あるかは分かるように）
	b.line("callers of %s (%s, depth %d): %s", r.Word, r.Engine, r.Depth, callerCounts(r))
	// 引数の値ごとの数は答えの要なので、行の一覧より先に書く（--max-chars で切られない）
	if len(r.Args) > 0 {
		var parts []string
		for i, a := range r.Args {
			if i == 15 {
				parts = append(parts, fmt.Sprintf("+%d more", len(r.Args)-15))
				break
			}
			parts = append(parts, fmt.Sprintf("%s%s x%d", clip(a.Value, 40), argValue(a.Resolved), a.Count))
		}
		if r.Value != "" {
			// 値ごとの数は --value で絞る前のもの。見出しの数（絞った後）と食い違って見えないよう言う
			total := 0
			for _, a := range r.Args {
				total += a.Count
			}
			b.line("arg %d by value, all %d call(s) before --value: %s", r.Arg, total, strings.Join(parts, ", "))
		} else {
			b.line("arg %d by value: %s", r.Arg, strings.Join(parts, ", "))
		}
	}
	if r.Value != "" {
		b.line("kept %d call(s) whose arg %d matches %s (text, regex, or the same macro value)", r.Matched, r.Arg, r.Value)
		if r.ValueUnread > 0 {
			b.line("left out %d call(s) whose argument could not be read", r.ValueUnread)
		}
	}
	if r.Locked {
		more := ""
		if !r.Held {
			more = " (--held shows what each holds)"
		}
		b.line("the name ends in _locked: each caller is expected to hold the lock%s", more)
	}
	rows := 0
	var hidden []string // 書かなかった行の場所（どこにあるかを数えて言う）
	var walk func(ns []engine.CallerNode, indent string)
	walk = func(ns []engine.CallerNode, indent string) {
		for _, n := range ns {
			rows++
			if rows > maxRows*3 {
				hidden = append(hidden, "  "+loc(n.File, n.Line))
				walk(n.Callers, indent) // 書かずに数える（残りの行数を正しく言う）
				continue
			}
			name := n.Func
			switch {
			case n.Define != "":
				name = "(#define " + n.Define + ")"
			case n.Pasted != "" && name == "":
				name = "(macro " + n.Pasted + ")"
			case name == "":
				name = "(registration)"
			}
			if n.WrittenBy != "" {
				name = n.Func + "(" + n.WrittenBy + ")"
			}
			stop := ""
			switch {
			case n.Grammar && strings.HasSuffix(strings.ToLower(n.File), ".l"):
				stop = "  [lexer rule action, not a C function: not walked]"
			case n.Grammar:
				stop = "  [grammar rule action, not a C function: called by the generated parser, not walked]"
			case n.Define != "":
				stop = "  [macro body uses it; not a call or a registration: `callers " + n.Define + "` follows the macro]"
			case n.Pasted != "":
				stop = "  [" + n.Pasted + " builds the name with ##; `expand " + n.File + ":" + strconv.Itoa(n.CallLine) + "` shows whether it calls it; not walked]"
			case n.Teardown != "":
				stop = "  [passed to " + n.Teardown + ": removes it, not a call path; not walked]"
			case n.Table && n.Slot != nil:
				stop = "  [pointer table: struct " + n.Slot.Struct + " ." + n.Slot.Member + "]"
			case n.Table:
				stop = "  [pointer table]"
			case n.Through != "":
				stop = "  [calls through " + n.Through + "]"
			case n.Param > 0 && n.Relay != "":
				stop = fmt.Sprintf("  [calls it through a parameter; handed on by %s]", n.Relay)
			case n.Param > 0:
				stop = fmt.Sprintf("  [calls it through parameter #%d]", n.Param)
			case n.ViaMacro != "":
				stop = "  [via macro " + n.ViaMacro + "]"
			case n.Indirect && n.Func != "":
				stop = "  [via pointer]"
			}
			switch n.Stop {
			case "visited":
				stop += "  [seen above]"
			case "no_callers":
				stop += "  [no callers: entry?]"
			case "table_use":
				stop += "  [uses the table, not a call path: not walked]"
			case "unused_table":
				stop += "  [table not used by name; check copies of it by hand]"
			case "fanout":
				stop += "  [not walked]"
			case "macro_written":
				stop += "  [written by the macro " + n.Func + ": its callers are not visible by name]"
			}
			if n.Reaches != "" {
				stop += "  -> " + n.Reaches
			}
			stop += when(n.When) + cond(n.Cond)
			if r.Held && n.Func != "" && !n.Table {
				stop += held(n.Held)
				if len(n.HeldOuter) > 0 {
					stop += "  [held by the callers above: " + strings.Join(n.HeldOuter, ", ") + "]"
				}
			}
			if n.Arg != "" {
				stop += fmt.Sprintf("  arg %d: %s", r.Arg, clip(n.Arg, 60)) + argValue(n.ArgValue)
			}
			// 開いて読むのは呼び出しの行。関数の定義の行は (def N) で添える
			b.line("%s%s  %s%s: %s%s", indent, name, loc(n.File, n.CallLine), defAt(n.Line, n.CallLine), clip(n.Text, 100), stop)
			moreCallRows(&b, indent+"  ", n.File, n.MoreCalls, r.Arg, r.Held)
			walk(n.Callers, indent+"  ")
		}
	}
	walk(r.Callers, "  ")
	if rows > maxRows*3 {
		how := "narrow with --dir or --glob, or count them with --group dir"
		if r.Depth > 1 {
			how = "narrow with --dir, --glob or a lower --depth, or count them with --group dir"
		}
		of := ""
		if r.Truncated {
			of = " (counted in the capped sample only)"
		}
		b.line("  ... %d more of %d rows not shown; where they are%s:", rows-maxRows*3, rows, of)
		for _, l := range cutSummary(hidden, 480) {
			b.line("  %s", l)
		}
		b.line("  ... %s", how)
	}
	dropped()
	b.hint(r.Hint)
	b.hint(engine.ProfileHint(r.CompiledOut))
	return b.String()
}

// callerCounts は呼び出し元の数: 直接の呼び出し（同じ関数の中の 2 つ目からも数える）、
// その関数とファイルの数、深さが 2 以上なら全部の段の行の数。
func callerCounts(r engine.CallersResult) string {
	calls := 0
	funcs, files := map[string]bool{}, map[string]bool{}
	for _, n := range r.Callers {
		calls += 1 + len(n.MoreCalls)
		funcs[n.Func+"\x00"+n.File] = true
		files[n.File] = true
	}
	s := fmt.Sprintf("%d call(s) in %d function(s) in %d file(s)", calls, len(funcs), len(files))
	if r.Depth > 1 {
		rows := 0
		var count func(ns []engine.CallerNode)
		count = func(ns []engine.CallerNode) {
			for _, n := range ns {
				rows++
				count(n.Callers)
			}
		}
		count(r.Callers)
		s += fmt.Sprintf("; %d row(s) over all levels", rows)
	}
	switch {
	case r.Truncated && r.Cap > 0:
		// 数は上限で切った一覧のもの。全部の数ではない
		s += fmt.Sprintf(" (capped: the first %d calling functions by path, a sample)", r.Cap)
	case r.Truncated:
		s += " (capped: a sample)"
	}
	return s
}

// CallersBy は by が空なら Callers、そうでなければ CallersGrouped。
func CallersBy(r engine.CallersResult, by string) string {
	if by == "" {
		return Callers(r)
	}
	return CallersGrouped(r, by)
}

// CheckCallersGroup は callers の group（func、file、dir、空）を確かめる。
func CheckCallersGroup(by string) error {
	switch by {
	case "", "func", "file", "dir":
		return nil
	}
	return fmt.Errorf("group must be func, file or dir, not %q", by)
}

// CallersGrouped は呼び出し元を、直接の呼び出しについて by（func、file、dir）ごとに数える。
// 行を並べる代わりに、どこから多く呼ばれているかを短く言う。
func CallersGrouped(r engine.CallersResult, by string) string {
	var b buf
	if len(r.Callers) == 0 {
		return Callers(r)
	}
	type group struct {
		key   string
		calls int
		funcs map[string]bool
		files map[string]bool
	}
	at := map[string]*group{}
	var gs []*group
	for _, n := range r.Callers {
		var k string
		switch by {
		case "func":
			k = n.Func
			if k == "" {
				k = "(registration)"
			}
			if n.File != "" {
				k += "  " + n.File
			}
		case "file":
			k = n.File
		default:
			k = path.Dir(strings.ReplaceAll(n.File, `\`, "/")) + "/"
		}
		g := at[k]
		if g == nil {
			g = &group{key: k, funcs: map[string]bool{}, files: map[string]bool{}}
			at[k] = g
			gs = append(gs, g)
		}
		g.calls += 1 + len(n.MoreCalls)
		g.funcs[n.Func] = true
		g.files[n.File] = true
	}
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].calls > gs[j].calls })
	b.line("callers of %s (%s) by %s: %s; %d group(s)", r.Word, r.Engine, by, callerCounts(r), len(gs))
	if r.Depth > 1 {
		b.line("(the groups count the direct callers only; the levels above are not counted)")
	}
	for i, g := range gs {
		if i == maxRows {
			b.line("  ... %d more group(s)", len(gs)-i)
			break
		}
		var fs []string
		for f := range g.funcs {
			if f != "" {
				fs = append(fs, f)
			}
		}
		sort.Strings(fs)
		sample := ""
		if by != "func" && len(fs) > 0 {
			if len(fs) > 4 {
				fs = append(fs[:4], "…")
			}
			sample = "  " + strings.Join(fs, ", ")
		}
		extra := ""
		if by == "dir" {
			extra = fmt.Sprintf(" in %d file(s)", len(g.files))
		}
		b.line("  %s  %d call(s)%s%s", g.key, g.calls, extra, sample)
	}
	b.hint(r.Hint)
	b.hint(engine.ProfileHint(r.CompiledOut))
	return b.String()
}

// argValue は引数の式をマクロの値まで計算した数を添える（無ければ空）。
func argValue(v string) string {
	if v == "" {
		return ""
	}
	return " (= " + v + ")"
}

// moreCallRowsMax は、同じ関数の中のほかの呼び出しを 1 行ずつ書く上限。残りは行番号だけ。
const moreCallRowsMax = 3

// moreCallRows は、呼び出し元の関数の中の 2 つ目からの呼び出しを、その関数の下に書く。
func moreCallRows(b *buf, indent, file string, ms []engine.MoreCall, arg int, withHeld bool) {
	if len(ms) == 0 {
		return
	}
	b.line("%s+%d more call(s) in this function:", indent, len(ms))
	for i, m := range ms {
		if i == moreCallRowsMax {
			var rest []string
			for _, x := range ms[i:] {
				s := strconv.Itoa(x.CallLine)
				if x.Arg != "" {
					// まとめた行でも、渡している式は落とさない
					s += " (" + clip(x.Arg, 40) + ")"
				}
				rest = append(rest, s)
			}
			b.line("%s  ... calls at %s", indent, strings.Join(rest, ", "))
			break
		}
		s := when(m.When)
		if withHeld {
			s += held(m.Held)
		}
		if m.Arg != "" {
			s += fmt.Sprintf("  arg %d: %s", arg, clip(m.Arg, 60)) + argValue(m.ArgValue)
		}
		b.line("%s  %s: %s%s", indent, loc(file, m.CallLine), clip(m.Text, 100), s)
	}
}

// defAt は呼び出しの行 call の後ろに添える、呼び出し元の関数の定義の行。同じ行か、
// 分からなければ空。
func defAt(def, call int) string {
	if def <= 0 || def == call {
		return ""
	}
	return fmt.Sprintf("  (def %d)", def)
}

func Callees(r engine.CalleesResult) string {
	var b buf
	name := r.Caller
	if name == "" {
		name = "(function)"
	}
	at := loc(r.File, r.Line)
	if r.EndLine > r.Line {
		at = fmt.Sprintf("%s-%d (these lines only)", at, r.EndLine)
	}
	b.line("callees of %s  %s  (depth %d; * = worth following)", name, at, r.Depth)
	if len(r.Callees) == 0 {
		b.line("  (no direct calls kept)")
	}
	var walk func(cs []engine.Callee, indent string)
	walk = func(cs []engine.Callee, indent string) {
		for _, c := range cs {
			mark := " "
			if c.Worth {
				mark = "*"
			}
			where := ""
			if c.Def != nil {
				where = loc(c.Def.File, c.Def.Line)
				if c.Defs > 1 {
					where += fmt.Sprintf(" (+%d)", c.Defs-1)
				}
			}
			var flags []string
			if c.Kind != "" {
				flags = append(flags, c.Kind)
			}
			if c.Def != nil {
				flags = append(flags, c.Confidence)
			}
			if c.Near {
				flags = append(flags, "near")
			}
			if c.Trivial {
				flags = append(flags, "trivial")
			}
			if c.Macro {
				flags = append(flags, "macro")
			}
			if c.NonCallable {
				flags = append(flags, "not callable")
			}
			if c.NotVisible {
				flags = append(flags, "not visible")
			}
			if c.Stop == "visited" {
				flags = append(flags, "seen above")
			}
			if c.Via != "" {
				flags = append(flags, "via pointer "+c.Via)
			}
			if c.ViaMacro != "" {
				flags = append(flags, "via macro "+c.ViaMacro)
			}
			if len(c.From) > 0 {
				flags = append(flags, "set from "+strings.Join(c.From, ", "))
			}
			if c.Param > 0 {
				flags = append(flags, fmt.Sprintf("parameter #%d: the function comes from the callers (callers --arg %d)", c.Param, c.Param))
			}
			b.line("%s%s%5d %s  %s  %s%s%s", indent, mark, c.CallLine, c.Name, strings.Join(flags, " "), where, when(c.When), cond(c.Cond))
			if c.Why != "" {
				b.line("%s        (%s: %s)", indent, c.Confidence, c.Why)
			}
			if c.Sig != "" {
				b.line("%s        %s", indent, c.Sig)
			}
			if c.Preview != "" {
				for _, l := range strings.Split(c.Preview, "\n") {
					b.line("%s        | %s", indent, l)
				}
			}
			file := ""
			if c.Def != nil {
				file = c.Def.File
			}
			writeIndirect(&b, c.Indirect, indent+"      ", file)
			walk(c.Children, indent+"      ")
		}
	}
	walk(r.Callees, "  ")
	writeIndirect(&b, r.Indirect, "  ", r.File)
	if len(r.Excluded.Macros) > 0 {
		b.line("excluded macros: %s", strings.Join(r.Excluded.Macros, ", "))
	}
	if len(r.Excluded.NonCallable) > 0 {
		b.line("excluded types/members: %s", strings.Join(r.Excluded.NonCallable, ", "))
	}
	if r.Truncated {
		b.line("hint: the call list was capped")
	}
	b.hint(engine.ProfileHint(r.CompiledOut))
	return b.String()
}

func writeIndirect(b *buf, calls []engine.IndirectCall, indent, file string) {
	if len(calls) == 0 {
		return
	}
	b.line("%sthrough pointers (targets = functions stored in that member or variable, as `targets FILE:LINE` finds them):", indent)
	for _, c := range calls {
		recv := c.Name
		switch {
		case c.Pointer:
			recv = c.Name + " (function-pointer variable)"
		case c.Receiver != "":
			recv = c.Receiver + "->" + c.Name
			if c.Table != "" {
				recv = c.Receiver + "." + c.Name
			}
		}
		b.line("%s %5d %s  %s", indent, c.CallLine, recv, clip(c.Text, 100))
		at := fmt.Sprintf("`targets %s:%d`", file, c.CallLine)
		if file == "" {
			at = "`targets FILE:LINE`"
		}
		switch {
		case !c.Resolved:
			b.line("%s         -> not looked up here; run %s", indent, at)
		case c.Total == 0 && c.Untyped == 0:
			b.line("%s         -> no function is stored in it by name in the tree; %s says where to look", indent, at)
		default:
			where := ""
			switch {
			case c.Table != "":
				where = " (only what the table " + c.Table + " holds)"
			case c.Struct != "":
				where = " in struct " + c.Struct
			}
			list := strings.Join(c.Targets, ", ")
			if c.Total > len(c.Targets) {
				list += fmt.Sprintf(", +%d more", c.Total-len(c.Targets))
			}
			extra := ""
			if c.Untyped > 0 {
				extra = fmt.Sprintf("; %d more of unknown owner type", c.Untyped)
			}
			b.line("%s         -> %d target(s)%s: %s%s; all with %s", indent, c.Total, where, list, extra, at)
		}
	}
}

func Path(r engine.PathResult) string {
	var b buf
	if !r.Found {
		if r.Visited == 0 && r.Hops == 0 {
			// 探さなかった（始まりの定義が無いなど）。理由は言い添えにある
			b.line("no path from %s to %s (not searched)", r.From, r.To)
			b.hint(r.Hint)
			return b.String()
		}
		b.line("no path from %s to %s within %d hop(s) (visited %d)", r.From, r.To, r.Hops, r.Visited)
		pathStops(&b, r)
		pathSearched(&b, r)
		b.hint(r.Hint)
		return b.String()
	}
	conf := ""
	if r.Confidence != "" {
		conf = ", confidence " + r.Confidence
	}
	if r.ViaPointers {
		// 直接の呼び出しだけの探索が枠や上限で切れていれば、直接の経路が無いとは言えない
		if r.DirectTruncated {
			conf += "; through function pointers (no direct call chain was found, but the direct search was cut short, so one may exist)"
		} else {
			conf += fmt.Sprintf("; through function pointers (no direct call chain within %d hop(s))", r.DirectDepth)
		}
	}
	b.line("path %s -> %s: %d hop(s)%s", r.From, r.To, r.Hops, conf)
	width := 0
	for _, s := range r.Path {
		if len(s.Func) > width {
			width = len(s.Func)
		}
	}
	for _, s := range r.Path {
		if s.File == "" {
			b.line("  %s", s.Func)
			continue
		}
		weak := ""
		if s.Confidence != "" && s.Confidence != "high" {
			weak = "  [" + s.Confidence + ": " + s.Why + "]"
		}
		b.line("  %-*s  %s  %s%s%s", width, s.Func, loc(s.File, s.CallLine), clip(s.Text, 100), cond(s.Cond), weak)
	}
	if r.ViaPointers {
		// 経路は見つかった。直接の経路が途切れた所の一覧は長く、失敗のように読めるので数だけ
		if n := len(r.Boundaries) + len(r.Stops); n > 0 {
			b.line("(the direct search stopped at %d call(s) through pointers or outside the tree; --json lists them)", n)
		}
	}
	pathSearched(&b, r)
	if r.Truncated {
		b.line("hint: the search was cut short on some branches (see the searched line); a shorter path may exist")
	}
	b.hint(r.Hint)
	return b.String()
}

// pathSearched は path がどこまで探したか（関数の数、段の数、時間、止めた上限）を 1 行で言う。
func pathSearched(b *buf, r engine.PathResult) {
	if r.Visited == 0 {
		return
	}
	s := fmt.Sprintf("searched: %d function(s), %d level(s) down from %s and %d up from %s", r.Visited, r.DepthDown, r.From, r.DepthUp, r.To)
	if r.Elapsed != "" {
		s += ", " + r.Elapsed
	}
	if r.PointerSearch {
		s += "; also through function pointers"
	}
	switch {
	case r.StoppedBy != "":
		s += "; stopped by the " + r.StoppedBy + " budget"
	case r.Truncated:
		s += "; budget not reached, but functions with many calls or callers were followed only in part"
	default:
		s += "; budget not reached"
	}
	b.line("%s", s)
}

// pathStops は探索が先へ進めなかった呼び出しを、種類ごとに短く並べる。
func pathStops(b *buf, r engine.PathResult) {
	if len(r.Boundaries) > 0 {
		b.line("the call chains end at these calls through function pointers (their targets could not be found):")
		for _, x := range r.Boundaries {
			call := "->" + x.Member + "("
			if x.Local {
				call = x.Member + "("
			}
			b.line("  %s  %s  %s  %s", x.Func, loc(x.File, x.Line), call, clip(x.Text, 90))
		}
	}
	groups := []struct{ kind, title string }{
		{engine.StopCallback, "functions passed to functions outside the tree (followed only as low-certainty hops)"},
		{engine.StopOutside, "calls to functions not defined in the tree"},
		{engine.StopOutsideMacro, "calls to names not defined in the tree that look like macros"},
		{engine.StopPasted, "calls of macros that build names with ##"},
	}
	for _, g := range groups {
		var items []string
		for _, st := range r.Stops {
			if st.Kind != g.kind {
				continue
			}
			it := st.Name
			if st.Passed != "" {
				it = st.Passed + " -> " + st.Name
			}
			if st.Count > 1 {
				it += fmt.Sprintf(" x%d", st.Count)
			}
			items = append(items, it+" ("+loc(st.File, st.Line)+")")
		}
		if len(items) == 0 {
			continue
		}
		total := r.StopTotals[g.kind]
		head := g.title
		if total > len(items) {
			head += fmt.Sprintf(" (top %d of %d)", len(items), total)
		}
		b.line("%s:", head)
		b.line("  %s", strings.Join(items, ", "))
	}
}

// Paths は path --all の答え。1 本ずつ Path と同じ形で並べる。
func Paths(r engine.PathsResult) string {
	if !r.Found {
		if len(r.Paths) == 1 {
			return Path(r.Paths[0])
		}
		var b buf
		b.line("no path from %s to %s", r.From, r.To)
		b.hint(r.Hint)
		return b.String()
	}
	var b buf
	b.line("%d path(s) from %s to %s (%s)", len(r.Paths), r.From, r.To, r.Elapsed)
	for i, p := range r.Paths {
		b.line("")
		b.line("#%d", i+1)
		// 1 本ごとの言い添えは全体のものと重なるので、経路の行だけを出す
		p.Hint = ""
		b.WriteString(Path(p))
	}
	b.hint(r.Hint)
	return b.String()
}

func Impact(r engine.ImpactResult) string {
	var b buf
	kind := r.Kind
	if kind == "" {
		kind = "no definition"
	}
	var defs []string
	for i, d := range r.Defs {
		if i == 3 {
			defs = append(defs, fmt.Sprintf("+%d", len(r.Defs)-3))
			break
		}
		defs = append(defs, loc(d.File, d.Line))
	}
	of := r.Word
	if r.Struct != "" {
		of = "struct " + r.Struct + " ." + r.Word
	}
	head := fmt.Sprintf("impact of %s (%s", of, kind)
	if len(defs) > 0 {
		head += "; " + strings.Join(defs, ", ")
	}
	if t := r.Tables(); t > 0 {
		b.line("%s): %d function(s) and %d pointer table(s) in %d level(s)", head, r.Total-t, t, len(r.Levels))
	} else {
		b.line("%s): %d function(s) in %d level(s)", head, r.Total, len(r.Levels))
	}
	for _, lv := range r.Levels {
		b.line("depth %d: %d", lv.Depth, len(lv.Funcs))
		for i, f := range lv.Funcs {
			if i == maxRows {
				b.more(i, len(lv.Funcs))
				break
			}
			verb := "calls"
			switch {
			case f.Table:
				verb = "(pointer table) holds"
			case f.Uses > 0:
				verb = "uses"
			case f.How != "":
				verb = f.How
			}
			extra := ""
			if f.Uses > 1 {
				extra = fmt.Sprintf(" (%d uses)", f.Uses)
			}
			if f.Entry {
				extra += "  [no callers: entry?]"
			}
			if f.PointerOnly {
				extra += "  [called only through pointers]"
			}
			at := f.CallLine
			if at <= 0 {
				at = f.Line
			}
			b.line("  %s  %s  %s %s%s%s%s", f.Func, loc(f.File, at), verb, f.Via, defAt(f.Line, at), extra, cond(f.Cond))
		}
	}
	if r.Untyped > 0 {
		b.line("not followed: %d use(s) whose type is not known (the receiver could not be followed, or the member name is passed to a macro; maybe struct %s):", r.Untyped, r.Struct)
		for _, s := range r.UntypedAt {
			b.line("  %s", clip(s, 140))
		}
		if r.Untyped > len(r.UntypedAt) {
			b.more(len(r.UntypedAt), r.Untyped)
		}
	}
	if len(r.FileScope) > 0 {
		b.line("used outside functions:")
		for _, s := range r.FileScope {
			b.line("  %s", clip(s, 140))
		}
	}
	if r.Dropped > 0 {
		b.line("left out %d call(s) that reach another definition of the same name (a static function in another file)", r.Dropped)
	}
	if r.MemberUnsure > 0 {
		b.line("not followed: %d call(s) through a table member whose receiver type could not be read (they may reach the table)", r.MemberUnsure)
	}
	tableNotes(&b, r.TableNotes)
	if len(r.Registrations) > 0 {
		b.line("passed through function pointers (callers through them are not followed):")
		for _, g := range r.Registrations {
			b.line("  %s  %s  %s", g.Name, loc(g.File, g.Line), clip(g.Text, 100))
		}
	}
	if len(r.ByDir) > 0 {
		parts := make([]string, len(r.ByDir))
		for i, d := range r.ByDir {
			parts[i] = fmt.Sprintf("%s %d", d.Dir, d.Funcs)
		}
		b.line("by dir: %s", strings.Join(parts, ", "))
	}
	if len(r.Entries) > 0 {
		es := append([]string(nil), r.Entries...)
		sort.Strings(es)
		if len(es) > 30 {
			es = append(es[:30], fmt.Sprintf("+%d", len(r.Entries)-30))
		}
		b.line("entries (nothing calls them): %s", strings.Join(es, ", "))
	}
	b.hint(r.Hint)
	b.hint(engine.ProfileHint(r.CompiledOut))
	return b.String()
}

func numbered(b *buf, start int, text string) {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	width := len(strconv.Itoa(start + len(lines)))
	for i, l := range lines {
		b.line("%*d\t%s", width, start+i, strings.TrimRight(l, "\r"))
	}
}

func Read(f engine.FileText) string {
	var b buf
	b.line("%s (lines %d-%d of %d)", f.File, f.Start, f.End, f.Total)
	width := len(strconv.Itoa(f.End))
	for i, l := range f.Lines {
		b.line("%*d\t%s", width, f.Start+i, l)
	}
	return b.String()
}

func Body(r engine.Body) string {
	var b buf
	if len(r.Blocks) > 0 || r.Body == "" {
		if len(r.Blocks) == 0 {
			b.line("%s: no matching case", r.File)
		}
		for _, bl := range r.Blocks {
			label := bl.Label
			if label == "" {
				label = "(block)"
			}
			b.line("%s:%d-%d  %s", r.File, bl.Start, bl.End, label)
			numbered(&b, bl.Start, bl.Body)
		}
		return b.String()
	}
	b.line("%s:%d-%d", r.File, r.Start, r.End)
	numbered(&b, r.Start, r.Body)
	return b.String()
}

func Symbols(o engine.Outline) string {
	var b buf
	b.line("%s: %d function(s)", o.File, len(o.Symbols))
	for _, s := range o.Symbols {
		if s.Detail != "" {
			b.line("  %d-%d  %s  %s", s.Start, s.End, s.Name, clip(s.Detail, 100))
		} else {
			b.line("  %d-%d  %s", s.Start, s.End, s.Name)
		}
	}
	// 関数以外は種類ごとに 1 行へ畳む（多いと関数より長くなるので、種類ごとに上限）
	kind := ""
	var row []string
	n := 0
	flush := func() {
		if kind == "" {
			return
		}
		more := ""
		if n > len(row) {
			more = fmt.Sprintf(" +%d more (--json)", n-len(row))
		}
		b.line("%s (%d): %s%s", kind, n, strings.Join(row, ", "), more)
	}
	for _, it := range o.Others {
		if it.Kind != kind {
			flush()
			kind, row, n = it.Kind, nil, 0
		}
		n++
		if len(row) < 25 {
			s := fmt.Sprintf("%s@%d", it.Name, it.Line)
			if it.Type != "" && (it.Kind == "variable" || it.Kind == "extern" || it.Kind == "typedef") {
				s = fmt.Sprintf("%s %s@%d", clip(it.Type, 30), it.Name, it.Line)
			}
			row = append(row, s)
		}
	}
	flush()
	return b.String()
}

func Ifdef(r engine.IfdefResult) string {
	var b buf
	tail := func() {
		if p := r.Profile; p != nil {
			s := "profile: " + p.State
			if len(p.Unchecked) > 0 {
				// 上のディレクトリの条件を読めていない。「コンパイルされる」と言い切らない
				s += " as far as read (not checked: " + strings.Join(p.Unchecked, ", ") + " has no Makefile or Kbuild in the tree)"
				if len(p.Unchecked) > 1 {
					s = strings.Replace(s, " has no ", " have no ", 1)
				}
			}
			if len(p.By) > 0 {
				what := "decided by "
				if p.State == "unknown" {
					what = "not given: "
				}
				s += " (" + what + strings.Join(p.By, ", ") + ")"
			}
			b.line("%s", s)
			if len(p.Sources) > 0 {
				b.line("profile from: %s", strings.Join(p.Sources, "; "))
			}
			if p.State == "unknown" {
				b.hint("pass the missing names with --define NAME[=VALUE] or --undef NAME; Kconfig select/depends on are not followed")
			}
		}
	}
	build := func() {
		g := r.Build
		if g == nil {
			return
		}
		if len(g.Frames) > 0 {
			b.line("file built only when (Kbuild; outermost first, all must hold):")
		}
		for i, f := range g.Frames {
			st := ""
			if r.Profile != nil && i < len(r.Profile.BuildFrames) {
				st = "  -> " + r.Profile.BuildFrames[i]
			}
			more := ""
			if f.More > 0 {
				more = fmt.Sprintf(" (+%d more line(s))", f.More)
			}
			if f.Text == "" {
				b.line("  %s  %s%s", f.At, f.Cond, st)
				continue
			}
			b.line("  %s  %s%s  [%s]%s", f.At, f.Text, more, f.Cond, st)
		}
		if g.Stop != "" {
			if len(g.Frames) == 0 {
				b.line("file-level build conditions (Kbuild): none found; %s", g.Stop)
			} else {
				b.line("  (%s)", g.Stop)
			}
		}
		if r.Profile == nil && len(g.Frames) > 0 {
			// 設定が無いと、ほかの問いの行にはこの条件が出ない（どの行も同じ条件で、長くなる）
			b.hint("rows of callers, refs and the other lists mark this file condition only when a build profile is given (--config .config or --define CONFIG_X)")
		}
	}
	if !r.Guarded {
		b.line("%s: not inside any #if", loc(r.File, r.Line))
		build()
		tail()
		return b.String()
	}
	if r.Profile == nil {
		b.line("%s is inside (outermost first; conditions are not evaluated):", loc(r.File, r.Line))
	} else {
		b.line("%s is inside (outermost first; evaluated with the profile):", loc(r.File, r.Line))
	}
	for i, f := range r.Frames {
		st := ""
		if r.Profile != nil && i < len(r.Profile.Frames) {
			st = "  -> " + r.Profile.Frames[i]
		}
		if f.Directive == "else" && f.Taken != "" {
			// #else の後ろに #if の条件をそのまま書くと、その条件のときと読めてしまう
			b.line("  %d  #else (taken when %s)%s", f.Line, f.Taken, st)
			continue
		}
		b.line("  %d  #%s %s%s", f.Line, f.Directive, f.Condition, st)
	}
	build()
	tail()
	return b.String()
}

func States(r engine.StatesResult) string {
	var b buf
	s := r.Summary
	of := s.Var
	if r.Struct != "" {
		of = "struct " + r.Struct + " ." + s.Var
	}
	b.line("%s: %d state(s), %d assignment(s) in %d file(s)", of, len(s.States), s.Total, r.Files)
	if s.Family != "" {
		b.line("family: %s", s.Family)
	}
	fn := func(i int) string {
		if i < 0 || i >= len(s.Funcs) {
			return "(outside functions)"
		}
		return s.Funcs[i]
	}
	for _, f := range s.From {
		from := f.From
		if from == "" {
			from = "? (source state not determined)"
		}
		b.line("from %s", from)
		for _, e := range f.Edges {
			nums := make([]string, len(e.Lines))
			for i, n := range e.Lines {
				nums[i] = strconv.Itoa(n)
			}
			extra := ""
			if e.Via != "" {
				extra += " via " + e.Via
			}
			if e.Fell {
				extra += " (fell through)"
			}
			b.line("  -> %s  %s:%s%s%s", e.To, fn(e.Fn), strings.Join(nums, ","), extra, when(e.When))
		}
	}
	if len(s.Unreached) > 0 {
		b.line("never assigned: %s", strings.Join(s.Unreached, ", "))
	}
	if r.Truncated {
		b.line("hint: capped; scope with --dir")
	}
	b.hint(r.Hint)
	return b.String()
}

func Structure(r engine.StructureResult) string {
	var b buf
	if !r.Built {
		if r.IndexMB > 0 {
			b.line("structure map not built (building reads the whole %d MB gtags index: seconds to minutes)", r.IndexMB)
		} else {
			b.line("structure map not available")
		}
		b.hint(r.Hint)
		return b.String()
	}
	stale := ""
	if r.Stale {
		stale = " (index is stale)"
	}
	omitted := ""
	if r.SameName > 0 {
		omitted = fmt.Sprintf("; left out %d same-name symbol(s) hiding %d reference(s)", r.SameName, r.SameNameRefs)
	}
	if r.LocalNames > 0 {
		omitted += fmt.Sprintf("; left out %d name(s) used only as local variables elsewhere (%s) hiding %d reference(s)",
			r.LocalNames, strings.Join(r.LocalSample, ", "), r.LocalRefs)
	}
	if r.Edge != nil {
		structureEdge(&b, r, omitted, stale)
		return b.String()
	}
	if r.Focus == "" {
		depth := ""
		if r.Depth > 0 {
			depth = fmt.Sprintf(" folded at depth %d", r.Depth)
		}
		b.line("structure%s (from>to:count, most referenced first; %d edge(s)%s%s)", depth, r.Total, omitted, stale)
		for _, e := range r.Edges {
			b.line("  %s", e)
		}
		return b.String()
	}
	files := ""
	if r.FileLevel {
		files = " file by file"
	}
	b.line("structure of %s%s: %d file(s), %d used from outside%s%s", r.Focus, files, r.Files, r.FilesOpen, omitted, stale)
	section := func(name string, es []string, total int) {
		if total > len(es) {
			b.line("%s: %d (top %d shown; raise --top)", name, total, len(es))
		} else {
			b.line("%s: %d", name, len(es))
		}
		for _, e := range es {
			b.line("  %s", e)
		}
	}
	c := engine.FocusCounts{Incoming: len(r.Incoming), Internal: len(r.Internal), Outgoing: len(r.Outgoing)}
	if r.Counts != nil {
		c = *r.Counts
	}
	section("incoming", r.Incoming, c.Incoming)
	section("internal", r.Internal, c.Internal)
	section("outgoing", r.Outgoing, c.Outgoing)
	return b.String()
}

// structureEdge は1エッジの中身。名前ごとに定義の場所と、使っている側のファイルを並べる
// （使う側が分からないと、次に開くファイルが決まらない）。
func structureEdge(b *buf, r engine.StructureResult, omitted, stale string) {
	e := r.Edge
	var view []string
	if r.Focus != "" {
		view = append(view, "focus "+r.Focus)
	}
	if r.FileLevel {
		view = append(view, "files")
	}
	if r.Depth > 0 {
		view = append(view, fmt.Sprintf("depth %d", r.Depth))
	}
	in := ""
	if len(view) > 0 {
		in = " (" + strings.Join(view, ", ") + ")"
	}
	b.line("edge %s>%s%s: %d symbol(s)%s%s", e.From, e.To, in, e.Total, omitted, stale)
	for _, s := range e.Symbols {
		users := ""
		if len(s.Users) > 0 {
			users = "  used by " + strings.Join(s.Users, ", ")
			if more := s.UsersTotal - len(s.Users); more > 0 {
				users += fmt.Sprintf(" (+%d more)", more)
			}
		}
		b.line("  %s  %s%s", s.Name, s.File, users)
	}
	if e.Truncated > 0 {
		b.line("%d more symbol(s) not shown (top %d of %d); raise --top", e.Truncated, len(e.Symbols), e.Total)
	}
	b.hint(r.Hint)
}

// membersMaxRows は members が出す行の上限（入れ子の行も数える）。ssl_st のような
// 大きな struct でも一覧が読める長さに留め、残りは --json に任せる。
const membersMaxRows = 150

func Members(r engine.MembersResult) string {
	var b buf
	if len(r.Fields) == 0 {
		b.line("%s: no members", r.Type)
		b.hint(r.Hint)
		return b.String()
	}
	head := r.Type
	if r.Struct != "" && r.Struct != r.Type {
		head += " -> " + r.Struct
	}
	if r.Def != nil {
		head += "  " + loc(r.Def.File, r.Def.Line)
	}
	order := ""
	if r.Order == "name" {
		order = " in name order"
	}
	b.line("%s: %d member(s)%s  (fp = function pointer: follow calls through it with targets)", head, len(r.Fields), order)
	if l := r.Layout; l != nil {
		switch {
		case l.Stopped != "":
			b.line("layout (%s estimate): size unknown because of %s", l.ABI, l.Stopped)
			b.line("  offsets written +N are bytes after the end of the nearest member above without an offset (its size is unknown; its end is assumed aligned for what follows)")
		default:
			b.line("layout (%s estimate): size %d, align %d", l.ABI, l.Size, l.Align)
		}
		if l.Conditional > 0 {
			without := ""
			if l.WithoutConditional != nil {
				without = fmt.Sprintf("; without them the size is %d", *l.WithoutConditional)
			}
			b.line("  %d member(s) under #if are counted as present (the first branch of each #if; #else branches are not counted)%s", l.Conditional, without)
		}
		b.line("  %6s %5s", "offset", "size")
		for _, n := range l.Notes {
			b.line("  note: %s", n)
		}
	}
	rows := 0
	total := countFieldRows(r.Fields)
	var walk func(fs []engine.Field, depth int) bool
	walk = func(fs []engine.Field, depth int) bool {
		for _, f := range fs {
			if rows == membersMaxRows {
				b.line("  ... %d more row(s); pass --json for all", total-rows)
				return false
			}
			rows++
			b.line("%s", memberRow(f, depth, r.Layout != nil))
			if len(f.Fields) > 0 && !walk(f.Fields, depth+1) {
				return false
			}
		}
		return true
	}
	walk(r.Fields, 0)
	b.hint(r.Hint)
	return b.String()
}

func countFieldRows(fs []engine.Field) int {
	n := len(fs)
	for _, f := range fs {
		n += countFieldRows(f.Fields)
	}
	return n
}

// memberRow は members の 1 行。layout なら先頭にオフセットと大きさの欄を置く。
func memberRow(f engine.Field, depth int, layout bool) string {
	mark := "  "
	if f.FuncPtr {
		mark = "fp"
	}
	col := ""
	if layout {
		off, size := "", ""
		if f.Offset != nil {
			off = strconv.FormatInt(*f.Offset, 10)
			if f.Bit != nil {
				off += "." + strconv.FormatInt(*f.Bit, 10)
			}
		} else if f.RelOffset != nil {
			off = "+" + strconv.FormatInt(*f.RelOffset, 10)
		}
		switch {
		case f.Bits != "" && f.Offset != nil:
			size = ":" + f.Bits
		case f.Size != nil:
			size = strconv.FormatInt(*f.Size, 10)
		}
		if f.NotCounted {
			off, size = "-", "-"
		}
		col = fmt.Sprintf("%6s %5s ", off, size)
	}
	name := f.Name
	typ := f.Type
	switch {
	case f.Kind != "" && f.Name == "":
		name, typ = "("+f.Kind+")", ""
	case f.Kind != "":
		typ = f.Kind + " { ... }"
		if strings.Contains(f.Type, "*") {
			typ += " *"
		}
	case f.Macro:
		name, typ = "(macro)", clip(f.Type, 80)
	}
	if f.Name == "" && f.Bits != "" {
		name = "(unnamed)"
	}
	var extra []string
	for i, a := range f.Array {
		v := ""
		if i < len(f.ArrayLen) {
			switch n := f.ArrayLen[i]; {
			case a == "":
				v = "[]"
			case n < 0:
				v = "[" + a + " = ?]"
			case strconv.FormatInt(n, 10) == a:
				v = "[" + a + "]"
			default:
				v = "[" + a + " = " + strconv.FormatInt(n, 10) + "]"
			}
		}
		extra = append(extra, v)
	}
	arr := strings.Join(extra, "")
	bits := ""
	if f.Bits != "" {
		bits = " : " + f.Bits
	}
	c := ""
	if len(f.Cond) > 0 {
		c = "  [#if " + strings.Join(f.Cond, " && ") + "]"
		if f.NotCounted {
			c += " (not counted)"
		}
	}
	return strings.TrimRight(fmt.Sprintf("  %s%s%s %s%s%s  %s%s", col, strings.Repeat("  ", depth), mark, name, arr, bits, clip(typ, 100), c), " ")
}

func TypeOf(r engine.TypeOfResult) string {
	var b buf
	if r.Struct == "" && r.Type != "" {
		// 型は読めた。struct ではない（スカラー、ポインタ、関数ポインタ）
		what := "not a struct"
		if r.FuncPtr {
			what = "a function pointer"
		}
		b.line("%s at %s: %s (%s)", r.Expr, loc(r.File, r.Line), r.Type, what)
		b.hint(r.Hint)
		return b.String()
	}
	if r.Struct == "" {
		b.line("%s at %s: type not found", r.Expr, loc(r.File, r.Line))
		b.hint(r.Hint)
		return b.String()
	}
	at := ""
	if r.Def != nil {
		at = "  " + loc(r.Def.File, r.Def.Line)
	}
	b.line("%s at %s: struct %s%s", r.Expr, loc(r.File, r.Line), r.Struct, at)
	return b.String()
}

func Targets(r engine.TargetsResult) string {
	var b buf
	head := "targets of ." + r.Member
	if r.Struct != "" {
		head += " in struct " + r.Struct
	}
	if r.Table != "" {
		head += " of the table " + r.Table
	}
	if r.Pointer {
		head = "targets of the function pointer " + r.Member
	}
	switch {
	case r.Call != nil && (r.Pointer || r.Receiver == ""):
		// 受け手の式が読めない呼び出し（`GetRmgr(id).rm_redo(x)`）は through を書かない
		head += fmt.Sprintf("  (call %s)", loc(r.Call.File, r.Call.Line))
	case r.Call != nil:
		head += fmt.Sprintf("  (call %s through %s)", loc(r.Call.File, r.Call.Line), r.Receiver)
	}
	b.line("%s: %d", head, len(r.Targets))
	locs := func(ls []engine.Loc) string {
		var s []string
		for _, a := range ls {
			s = append(s, loc(a.File, a.Line))
		}
		return strings.Join(s, ", ")
	}
	row := func(t engine.Target) {
		def := "(no definition: a macro or outside the tree)"
		switch {
		case t.ParamOf != "":
			def = "(a parameter of " + t.ParamOf + ": the value comes from its callers)"
		case t.Def != nil && t.MadeBy != "":
			def = loc(t.Def.File, t.Def.Line) + " (made by the macro " + t.MadeBy + "; `expand` that line)"
		case t.Def != nil:
			def = loc(t.Def.File, t.Def.Line)
		}
		var where []string
		if len(t.At) > 0 {
			var at []string
			for _, a := range t.At {
				at = append(at, loc(a.File, a.Line)+when(a.When)+cond(a.Cond))
			}
			where = append(where, "set at "+strings.Join(at, ", "))
		}
		if len(t.ByPosition) > 0 {
			where = append(where, "by position at "+locs(t.ByPosition))
		}
		more := ""
		if shown := len(t.At) + len(t.ByPosition); t.Places > shown {
			more = fmt.Sprintf(" (+%d more)", t.Places-shown)
		}
		b.line("  %s  %s  %s%s", t.Func, def, strings.Join(where, "; "), more)
	}
	for i, t := range r.Targets {
		if i == maxRows {
			b.more(i, len(r.Targets))
			break
		}
		row(t)
	}
	if len(r.Untyped) > 0 {
		b.line("owner type unknown (may belong to another struct with a .%s member): %d", r.Member, len(r.Untyped))
		for i, t := range r.Untyped {
			if i == maxRows {
				b.more(i, len(r.Untyped))
				break
			}
			row(t)
		}
	}
	if r.OtherTypes > 0 {
		b.line("left out %d assignment(s) to .%s of other struct types", r.OtherTypes, r.Member)
	}
	if r.OtherTables > 0 {
		b.line("left out %d assignment(s) to .%s in other tables than %s", r.OtherTables, r.Member, r.Table)
	}
	switch {
	case r.Pointer:
		b.line("not visible: values copied from another pointer, and assignments made outside the tree")
	case r.Struct == "":
		b.line("not visible: tables filled by position ({ f, g }, read only when the type is known), copies of the pointer")
	default:
		b.line("not visible: copies of the pointer from elsewhere, and positions miscounted by nested structs (check the by-position lines)")
	}
	// hint の行は最後に置く（長い答えを切るとき、最後に並ぶ hint の行だけを残す）
	if r.Truncated {
		b.line("hint: the assignment list was capped; narrow with --dir")
	}
	b.hint(r.Hint)
	return b.String()
}

func Includes(r engine.IncludesResult) string {
	var b buf
	verb := "includes"
	if r.Reverse {
		verb = "is included by"
	}
	extra := ""
	if r.Reverse && r.Sources > 0 {
		extra = fmt.Sprintf("; %d source file(s) reached", r.Sources)
	}
	b.line("%s %s: %d file(s) in %d level(s)%s", r.File, verb, r.Total, len(r.Levels), extra)
	if r.Filter != "" {
		b.line("listed: %d of them (%s)", r.Listed, r.Filter)
	}
	for _, lv := range r.Levels {
		b.line("depth %d: %d", lv.Depth, len(lv.Files))
		if r.Count {
			continue
		}
		for i, f := range lv.Files {
			if i == maxRows {
				b.more(i, len(lv.Files))
				break
			}
			b.line("  %s", f)
		}
	}
	// 近さで選んだ #include は、ビルドの -I の順では別のヘッダーのことがある
	if len(r.Guessed) > 0 && r.Count {
		b.line("guessed: %d #include(s) matched several headers of the same name; the nearest was taken", len(r.Guessed))
	} else if len(r.Guessed) > 0 {
		b.line("guessed: %d #include(s) matched several headers of the same name; the nearest was taken, which the build's -I order may not do", len(r.Guessed))
		for i, g := range r.Guessed {
			if i == maxRows {
				b.more(i, len(r.Guessed))
				break
			}
			b.line("  %s -> %s (also: %s)", g.From, g.To, strings.Join(g.Others, ", "))
		}
	}
	b.hint(r.Hint)
	return b.String()
}

func Macros(rs []engine.MacroValue) string {
	var b buf
	for _, m := range rs {
		at := ""
		if m.Def != nil {
			at = "  " + loc(m.Def.File, m.Def.Line)
		}
		if m.Function {
			// 関数形式のマクロには値が無い。定義（引数と本体）をそのまま見せる
			b.line("%s(%s): function-like macro%s", m.Name, strings.Join(m.Params, ", "), at)
			if m.Body != "" {
				b.line("  = %s", m.Body)
			}
		} else if m.Value == "" {
			b.line("%s: no value%s", m.Name, at)
		} else {
			hex := ""
			if m.Hex != "" {
				hex = " (" + m.Hex + ")"
			}
			b.line("%s = %s%s%s", m.Name, m.Value, hex, at)
			if len(m.Via) > 0 {
				b.line("  via %s", strings.Join(m.Via, ", "))
			}
		}
		if len(m.Profile) > 0 {
			b.line("  from the profile: %s", strings.Join(m.Profile, ", "))
		}
		b.hint(m.Hint)
	}
	return b.String()
}

// Enum は enum のメンバーと値の一覧。
func Enum(r engine.EnumResult) string {
	var b buf
	for i, en := range r.Enums {
		if i > 0 {
			b.line("")
		}
		name := "(anonymous)"
		switch {
		case en.Typedef != "" && en.Tag != "" && en.Tag != en.Typedef:
			name = en.Typedef + " (enum " + en.Tag + ")"
		case en.Typedef != "":
			name = en.Typedef
		case en.Tag != "":
			name = en.Tag
		}
		b.line("enum %s  %s  %d members", name, loc(en.File, en.Line), len(en.Members))
		for _, m := range en.Members {
			mark := " "
			if en.Asked == m.Name {
				mark = ">"
			}
			val := "?"
			if m.Value != "" {
				val = m.Value
				if m.Hex != "" && m.Hex != "0x"+m.Value {
					val += " (" + m.Hex + ")"
				}
			}
			row := fmt.Sprintf("%s %d  %s = %s", mark, m.Line, m.Name, val)
			if m.Expr != "" && m.Expr != m.Value && !strings.EqualFold(m.Expr, m.Hex) {
				row += "  [= " + clip(m.Expr, 60) + "]"
			}
			if len(m.Cond) > 0 {
				row += "  [" + strings.Join(m.Cond, " && ") + "]"
			}
			if m.Value == "" && m.Why != "" {
				row += "  (" + m.Why + ")"
			}
			if m.Comment != "" {
				row += "  // " + clip(m.Comment, 100)
			}
			b.line("%s", row)
		}
	}
	b.hint(r.Hint)
	return b.String()
}

// Values は値が一致した定数の一覧。
func Values(r engine.ValueResult) string {
	var b buf
	head := r.Value
	if r.Hex != "" {
		head += " (" + r.Hex + ")"
	}
	if r.Prefix != "" {
		head += ", names starting with " + r.Prefix
	}
	if bs := r.Bits; bs != nil {
		var names []string
		for _, p := range bs.Parts {
			names = append(names, p.Name)
		}
		if bs.Remainder != "" {
			names = append(names, bs.Remainder)
		}
		fam := ""
		if bs.Family != "" {
			fam = " (" + bs.Family + ")"
		}
		b.line("%s as bits: %s%s", head, strings.Join(names, " | "), fam)
		for _, p := range bs.Parts {
			row := fmt.Sprintf("  %-8s %s  %s", p.Value, p.Name, loc(p.File, p.Line))
			if n := len(p.Aliases); n > 0 {
				as := p.Aliases
				if n > 5 {
					as = append(as[:5:5], "+"+strconv.Itoa(n-5)+" more")
				}
				row += "  (same value: " + strings.Join(as, ", ") + ")"
			}
			b.line("%s", row)
		}
		if bs.Remainder != "" {
			b.line("  %-8s (no single-bit constant%s)", bs.Remainder, fam)
		}
		for _, m := range bs.Masks {
			b.line("  mask %s = %s fits inside  %s", m.Name, m.Value, loc(m.File, m.Line))
		}
		for _, o := range bs.Others {
			b.line("  other family: %s", o)
		}
	}
	b.line("%s: %d match(es) among %d constants with a known value", head, len(r.Hits), r.Checked)
	for _, h := range r.Hits {
		row := fmt.Sprintf("  %s %s  %s", h.Kind, h.Name, loc(h.File, h.Line))
		if h.Family != "" {
			row += "  in " + h.Family
		}
		if h.Expr != "" && h.Expr != r.Value && !strings.EqualFold(h.Expr, r.Hex) {
			row += "  [= " + clip(h.Expr, 60) + "]"
		}
		if len(h.Cond) > 0 {
			row += "  [" + strings.Join(h.Cond, " && ") + "]"
		}
		if h.Comment != "" {
			row += "  // " + clip(h.Comment, 80)
		}
		b.line("%s", row)
	}
	b.hint(r.Hint)
	return b.String()
}

func DiffImpact(r engine.DiffImpactResult) string {
	var b buf
	tables := 0
	for _, f := range r.Funcs {
		if f.Table {
			tables++
		}
	}
	if tables > 0 {
		b.line("diff: %d file(s), %d starting point(s), %d function(s) and %d pointer table(s) reached", len(r.Files), len(r.Seeds), len(r.Funcs)-tables, tables)
	} else {
		b.line("diff: %d file(s), %d starting point(s), %d function(s) reached", len(r.Files), len(r.Seeds), len(r.Funcs))
	}
	if len(r.Missing) > 0 {
		b.line("not in the tree: %s", strings.Join(r.Missing, ", "))
	}
	if len(r.Deleted) > 0 {
		b.line("deleted by the diff (bodies no longer in the tree; names searched in what remains): %s", strings.Join(r.Deleted, ", "))
	}
	if len(r.Renamed) > 0 {
		b.line("renamed (includes of the old name break): %s", strings.Join(r.Renamed, ", "))
	}
	b.line("changed:")
	for _, s := range r.Seeds {
		what := s.Kind
		if s.Lines != "" {
			what += " (lines " + s.Lines + ")"
		}
		at := s.File
		if s.Line > 0 {
			at = loc(s.File, s.Line)
		}
		b.line("  %s  %s  %s", s.Name, at, what)
	}
	depth := 0
	shown := 0
	for _, f := range r.Funcs {
		if f.Depth != depth {
			depth = f.Depth
			n := 0
			for _, g := range r.Funcs {
				if g.Depth == depth {
					n++
				}
			}
			b.line("depth %d: %d", depth, n)
			shown = 0
		}
		if shown == maxRows {
			b.line("  ... (more not shown; narrow with --dir or a lower --depth)")
			shown++
			continue
		}
		if shown > maxRows {
			continue
		}
		shown++
		// impact NAME の行と同じ書き方で、すぐ下の段の名前を出す（鎖を読めるように）
		verb := "calls"
		switch {
		case f.Table:
			verb = "(pointer table) holds"
		case f.How != "":
			verb = f.How
		}
		extra := ""
		if f.CallLine > 0 && len(f.From) == 1 {
			extra = fmt.Sprintf(" at %d", f.CallLine)
		}
		if len(r.Seeds) > 1 && len(f.Changes) > 0 {
			extra += "  [change: " + strings.Join(f.Changes, ", ") + "]"
		}
		if f.Entry {
			extra += "  [no callers: entry?]"
		}
		if f.PointerOnly {
			extra += "  [called only through pointers]"
		}
		b.line("  %s  %s  %s %s%s%s", f.Func, loc(f.File, f.Line), verb, strings.Join(f.From, ", "), extra, cond(f.Cond))
	}
	for _, h := range r.Headers {
		capped := ""
		if h.Capped {
			capped = " (capped)"
		}
		b.line("header %s is included by %d file(s), %d of them source files%s", h.Header, h.Files, h.Sources, capped)
	}
	tableNotes(&b, r.TableNotes)
	if len(r.ByDir) > 0 {
		var parts []string
		for _, d := range r.ByDir {
			parts = append(parts, fmt.Sprintf("%s %d", d.Dir, d.Funcs))
		}
		b.line("by dir: %s", strings.Join(parts, ", "))
	}
	b.hint(r.Hint)
	return b.String()
}

// MinMaxChars は max_chars（--max-chars）に渡せる最小の値（0 は「切らない」）。
// これより小さいと、切ったことの知らせと索引の注意が入らず、切れた答えが完全に見える。
const MinMaxChars = 300

// CheckMaxChars は max_chars の値を確かめる。0（切らない）か MinMaxChars 以上。
func CheckMaxChars(n int) error {
	if n == 0 || n >= MinMaxChars {
		return nil
	}
	return fmt.Errorf("max-chars must be 0 or at least %d, room for the cut notice and the index warning (got %d)", MinMaxChars, n)
}

func Context(r engine.ContextResult) string { return ContextFit(r, 0) }

// ContextFit は context の答えを max 文字（0 なら切らない）に収める。全体を後ろから切ると
// 呼び出し先・呼び出し元・型（context を使う理由）が消えて本体だけが残るので、部分ごとに
// 予算を割る: 頭（シグネチャ）・呼び出し先の上位・呼び出し元の上位・型は最小限を残し、
// 本体から縮める。余れば一覧を元の長さに戻す。
func ContextFit(r engine.ContextResult, max int) string {
	n := utf8.RuneCountInString
	draw := func(f func(*buf)) string {
		var b buf
		f(&b)
		return b.String()
	}
	all := len(r.Callees) + len(r.Through) + len(r.Callers)
	lists := func(nCalls, nThrough, nCallers int) string {
		return draw(func(b *buf) { contextLists(b, r, nCalls, nThrough, nCallers) })
	}
	headText := draw(func(b *buf) { contextHead(b, r, 0) })
	tail := draw(func(b *buf) { contextTail(b, r) })
	full := lists(all, all, all)
	bodyAll := draw(func(b *buf) { contextBody(b, r, false, 0) })
	if max <= 0 || n(headText)+n(bodyAll)+n(full)+n(tail) <= max {
		return headText + bodyAll + full + tail
	}
	// 頭のコメントは短くする。一覧の最小限（呼び出し先 8、関数ポインタ 3、呼び出し元 5。
	// 入らなければもっと少なく）を先に取る
	// 行も長い条件や理由の分を切る（行の頭の名前と場所を残す。hint の行は切らない）
	clipLines := func(t string) string {
		var out strings.Builder
		for _, l := range strings.Split(strings.TrimRight(t, "\n"), "\n") {
			if rs := []rune(l); len(rs) > 140 && !strings.HasPrefix(l, "hint:") {
				l = string(rs[:139]) + "…"
			}
			out.WriteString(l + "\n")
		}
		return out.String()
	}
	headText = clipLines(draw(func(b *buf) { contextHead(b, r, 160) }))
	tail = clipLines(tail)
	lists = func(nCalls, nThrough, nCallers int) string {
		return clipLines(draw(func(b *buf) { contextLists(b, r, nCalls, nThrough, nCallers) }))
	}
	nc, nt, nr := 8, 3, 5
	minLists := lists(nc, nt, nr)
	for _, k := range [][3]int{{5, 2, 3}, {3, 1, 2}} {
		if n(headText)+n(tail)+n(minLists)+200 <= max {
			break
		}
		nc, nt, nr = k[0], k[1], k[2]
		minLists = lists(nc, nt, nr)
	}
	if n(headText)+n(tail)+n(minLists)+200 > max {
		// まだ入らなければ、コメントを落とす（シグネチャは残す）
		headText = clipLines(draw(func(b *buf) { contextHead(b, r, -1) }))
	}
	room := max - n(headText) - n(tail) - n(minLists) - 200
	bodyText := draw(func(b *buf) { contextBody(b, r, true, room) })
	room -= n(bodyText)
	// 余りで一覧を戻す（呼び出し先、呼び出し元、関数ポインタの順に）
	listText := minLists
	for _, step := range []func(){func() { nc = all }, func() { nr = all }, func() { nt = all }} {
		pc, pt, pr := nc, nt, nr
		step()
		t := lists(nc, nt, nr)
		if n(t)-n(listText) > room {
			nc, nt, nr = pc, pt, pr
			continue
		}
		room -= n(t) - n(listText)
		listText = t
	}
	return headText + bodyText + listText + tail
}

// contextHead は見出しとシグネチャとコメント。doc が 0 より大きければコメントをその長さで
// 切り、負ならコメントを書かない。
func contextHead(b *buf, r engine.ContextResult, doc int) {
	defs := ""
	if r.Defs > 1 {
		defs = fmt.Sprintf(", %d definitions of this name", r.Defs)
	}
	b.line("context of %s  %s  (%d lines%s)%s", r.Func, loc(r.Def.File, r.Def.Line), r.Lines, defs, cond(r.Cond))
	if r.Def.Sig != "" {
		b.line("  %s", r.Def.Sig)
	}
	if r.Def.Doc != "" && doc >= 0 {
		d := r.Def.Doc
		if doc > 0 {
			d = clip(d, doc)
		}
		b.line("  // %s", d)
	}
}

// contextBody は本体を書く。limit なら room 文字に収まる所まで書き、残りは読み方の印にする。
func contextBody(b *buf, r engine.ContextResult, limit bool, room int) {
	start := b.Len()
	b.line("body:")
	cut := func(from int) {
		last := r.Body[len(r.Body)-1].End
		b.line("      ... lines %d-%d not shown to fit the size limit (read %s:%d-%d)", from, last, r.Def.File, from, last)
	}
	for _, c := range r.Body {
		if c.Elided {
			if limit && b.Len()-start > room {
				cut(c.Start)
				return
			}
			b.line("      ... %d line(s) skipped (read %s:%d-%d)", c.End-c.Start+1, r.Def.File, c.Start, c.End)
			continue
		}
		for i, l := range strings.Split(c.Text, "\n") {
			if limit && b.Len()-start > room {
				cut(c.Start + i)
				return
			}
			b.line("%6d  %s", c.Start+i, l)
		}
	}
}

func contextLists(b *buf, r engine.ContextResult, nCalls, nThrough, nCallers int) {
	if len(r.Callees) > 0 {
		b.line("calls (worth following, most interesting first):")
		for i, c := range r.Callees {
			if i == nCalls {
				b.line("  ... %d more (size limit; `callees %s` lists them)", len(r.Callees)-i, r.Func)
				break
			}
			where := ""
			if c.Def != nil {
				where = loc(c.Def.File, c.Def.Line)
			}
			extra := ""
			if c.Via != "" {
				extra = "  via pointer " + c.Via
			}
			if c.ViaMacro != "" {
				extra = "  via macro " + c.ViaMacro
			}
			if c.Why != "" {
				extra += "  [" + c.Why + "]"
			}
			b.line("  %5d %s  %s  %s%s%s%s", c.CallLine, c.Name, c.Confidence, where, extra, when(c.When), cond(c.Cond))
		}
	}
	if len(r.Through) > 0 {
		b.line("through function pointers:")
		for i, h := range r.Through {
			if i == nThrough {
				b.line("  ... %d more (size limit)", len(r.Through)-i)
				break
			}
			to := "targets unknown"
			if len(h.Targets) > 0 {
				to = strings.Join(h.Targets, ", ")
			}
			s := ""
			if h.Struct != "" {
				s = " (struct " + h.Struct + ")"
			}
			b.line("  %5d %s  -> %s%s", h.Line, clip(h.Call, 70), to, s)
		}
	}
	if len(r.Callers) > 0 {
		b.line("called by:")
		for i, n := range r.Callers {
			if i == nCallers {
				b.line("  ... %d more (size limit; `callers %s` lists them)", len(r.Callers)-i, r.Func)
				break
			}
			name := n.Func
			if name == "" {
				name = "(registration)"
			}
			tag := ""
			switch {
			case n.Table && n.Slot != nil:
				tag = "  [table: struct " + n.Slot.Struct + " ." + n.Slot.Member + "]"
			case n.ViaMacro != "":
				tag = "  [via macro " + n.ViaMacro + "]"
			}
			if len(n.MoreCalls) > 0 {
				tag += fmt.Sprintf("  (+%d more call(s) in this function)", len(n.MoreCalls))
			}
			b.line("  %s  %s  %s%s%s%s", name, loc(n.File, n.CallLine), clip(n.Text, 80), tag, when(n.When), cond(n.Cond))
			for _, t := range n.Callers {
				if t.Through != "" {
					b.line("    %s  %s  calls through %s", t.Func, loc(t.File, t.CallLine), t.Through)
				}
			}
		}
	} else if s := contextSection(r, "callers"); s.State == engine.SectionFailed {
		b.line("called by: not looked up (%s)", s.Reason)
	} else {
		b.line("called by: none found (function pointers and macros can hide callers)")
	}
}

func contextTail(b *buf, r engine.ContextResult) {
	if len(r.Types) > 0 {
		b.line("types in the signature:")
		for _, t := range r.Types {
			at := ""
			if t.Def != nil {
				at = loc(t.Def.File, t.Def.Line)
			}
			fp := ""
			if t.FuncPtr > 0 {
				fp = fmt.Sprintf(", %d function pointer(s)", t.FuncPtr)
			}
			b.line("  %s  %s  %d member(s)%s  (members %s)", t.Name, at, t.Members, fp, strings.Fields(t.Name)[0])
		}
	}
	// 引けなかった・切った部分は、一覧が空でも全部でもないことを言う
	for _, s := range r.Sections {
		if s.State != engine.SectionOK {
			b.line("%s: %s (%s)", s.Name, s.State, s.Reason)
		}
	}
	b.hint(r.Hint)
}

// contextSection は名前の部分の取れ具合（無ければ ok）。
func contextSection(r engine.ContextResult, name string) engine.ContextSection {
	for _, s := range r.Sections {
		if s.Name == name {
			return s
		}
	}
	return engine.ContextSection{Name: name, State: engine.SectionOK}
}

func Unused(r engine.UnusedResult) string {
	var b buf
	var sure, maybe []engine.UnusedFunc
	for _, f := range r.Funcs {
		if f.Maybe == "" {
			sure = append(sure, f)
		} else {
			maybe = append(maybe, f)
		}
	}
	if r.Global {
		b.line("unused functions with external linkage in %s: %d, and %d that may be used in ways text does not show (%d of %d function(s) left after %d file(s), %s)",
			r.Scope, len(sure), len(maybe), len(r.Funcs), r.Candidates, r.Files, r.Elapsed)
		if len(r.Excluded) > 0 {
			var why []string
			for k, n := range r.Excluded {
				why = append(why, fmt.Sprintf("%d %s", n, k))
			}
			sort.Strings(why)
			b.line("left out: %s", strings.Join(why, "; "))
		}
	} else {
		b.line("unused static functions in %s: %d, and %d that may be used in ways text does not show (%d file(s) read)", r.Scope, len(sure), len(maybe), r.Files)
	}
	for i, f := range sure {
		if i == maxRows*2 {
			b.more(i, len(sure))
			break
		}
		mark := ""
		if f.Marked {
			mark = "  (marked __maybe_unused)"
		}
		b.line("  %s  %s%s%s", loc(f.File, f.Line), f.Func, mark, unusedCond(f))
	}
	if len(maybe) > 0 {
		b.line("may be used:")
		for i, f := range maybe {
			if i == maxRows {
				b.more(i, len(maybe))
				break
			}
			b.line("  %s  %s  (%s)%s", loc(f.File, f.Line), f.Func, f.Maybe, unusedCond(f))
		}
	}
	if len(r.Funcs) > 0 && !r.Global {
		b.line("static functions are callable only from their own file, and nothing in the file names these (uses under #if 0 and in comments do not count; names that macros in the tree build with ## are listed under may be used)")
	}
	b.hint(r.Hint)
	return b.String()
}

// unusedCond は unused の行に付ける #if の条件。コンパイルされないと分かれば、その理由。
func unusedCond(f engine.UnusedFunc) string {
	if len(f.If) == 0 && f.CompiledOut == "" {
		return ""
	}
	s := "  [under #if " + strings.Join(f.If, " && ")
	if f.CompiledOut != "" {
		s += "; compiled out: " + f.CompiledOut
	}
	return s + "]"
}

func Logsite(r engine.LogsiteResult) string {
	var b buf
	what := "log text"
	if r.Format {
		what = "format"
	}
	if len(r.Groups) > 0 {
		head := fmt.Sprintf("%d place(s) that can print this %s, counted per %s (searched for %s", r.Stmts, what, r.Group, quoted(r.Pieces))
		if r.More > 0 {
			// 数は書かない（--limit には上限があり、全部は出せないことがある）
			head += fmt.Sprintf("; showing %d of %d, --limit shows more", len(r.Groups), len(r.Groups)+r.More)
		}
		b.line("%s)", head)
		w := 0
		for _, g := range r.Groups {
			w = max(w, len(g.Key))
		}
		for _, g := range r.Groups {
			fn := ""
			if g.Func != "" && r.Group != "func" {
				fn = " [" + g.Func + "]"
			}
			b.line("  %-*s  %3d  (%d with the best score)  e.g. %s%s", w, g.Key, g.Count, g.Best, loc(g.File, g.Line), fn)
		}
		if r.Ties > 1 {
			b.line("%d place(s) share the best score", r.Ties)
		}
		b.hint(r.Hint)
		return b.String()
	}
	if len(r.Hits) == 0 {
		b.line("no source line prints this %s (searched for %s)", what, quoted(r.Pieces))
		b.hint(r.Hint)
		return b.String()
	}
	head := fmt.Sprintf("%d place(s) that can print this %s, best first (searched for %s", len(r.Hits)+r.More, what, quoted(r.Pieces))
	if r.More > 0 {
		head += fmt.Sprintf("; showing %d", len(r.Hits))
	}
	b.line("%s)", head)
	for _, h := range r.Hits {
		where := ""
		switch {
		case h.Func != "":
			where = fmt.Sprintf(" [%s@%d]", h.Func, h.FuncAt)
		case h.Table != "":
			where = fmt.Sprintf(" [table %s]", h.Table)
		}
		call := h.Call
		if h.Inner != "" {
			call += " > " + h.Inner
		}
		if h.Level != "" {
			call += " (" + h.Level + ")"
		}
		if call != "" {
			call = "  " + call
		}
		fit := fmt.Sprintf("%d/%d format chars", h.Matched, h.Literal)
		if h.Full {
			fit = "whole format"
		}
		b.line("  %s%s%s  matched %s%s%s", loc(h.File, h.Line), where, call, fit, when(h.When), cond(h.Cond))
		b.line("      %s", clip(strconv.Quote(h.Format), 160))
		if h.Inside != nil {
			b.line("      printed inside the prefix of %s (its %%s/%%pV takes this text)", loc(h.Inside.File, h.Inside.Line))
		}
		if h.Key != "" {
			b.line("      table entry %s; code uses that name in %d place(s), raising sites first", h.Key, h.RaisedTotal)
			for _, x := range h.Raised {
				f := ""
				if x.Func != "" {
					f = " [" + x.Func + "]"
				}
				b.line("        %s%s  %s", loc(x.File, x.Line), f, x.Text)
			}
		}
	}
	if r.Ties > 1 {
		b.line("%d place(s) share the best score", r.Ties)
	}
	b.hint(r.Hint)
	return b.String()
}

func quoted(xs []string) string {
	var q []string
	for _, x := range xs {
		q = append(q, strconv.Quote(x))
	}
	if len(q) == 0 {
		return "nothing"
	}
	return strings.Join(q, ", ")
}

// Cycles は再帰（#include の循環）を、循環ごとに 1 周の並びで出す。
func Cycles(r engine.CyclesResult) string {
	var b buf
	what, unit, single, inside, self := "recursion", "function(s)", "function calling itself", "calls", "calls"
	if r.Includes {
		what, unit, single, inside, self = "include cycles", "file(s)", "file including itself", "#includes", "includes"
	}
	b.line("%s under %s: %d cycle(s), %d of them a single %s (%d %s, %d edge(s), %d file(s) read, %s)",
		what, r.Scope, r.Total, r.Self, single, r.Nodes, unit, r.Edges, r.Files, r.Elapsed)
	for i, c := range r.Cycles {
		if i == maxRows {
			b.more(i, len(r.Cycles))
			break
		}
		if c.Size == 1 && len(c.Loop) == 1 {
			ed := c.Loop[0]
			b.line("  %s  %s  %s itself: %s", c.Nodes[0].Name, loc(ed.File, ed.Line), self, clip(ed.Text, 90))
			continue
		}
		var names []string
		for _, n := range c.Nodes {
			names = append(names, n.Name)
		}
		if c.Size > len(c.Nodes) {
			names = append(names, fmt.Sprintf("+%d more", c.Size-len(c.Nodes)))
		}
		b.line("  cycle of %d: %s", c.Size, clip(strings.Join(names, " "), 160))
		width := 0
		for _, ed := range c.Loop {
			width = max(width, len(ed.From))
		}
		for _, ed := range c.Loop {
			b.line("    %-*s -> %s  %s  %s", width, ed.From, ed.To, loc(ed.File, ed.Line), clip(ed.Text, 90))
		}
		if c.EdgesTotal > len(c.Loop) {
			b.line("    (%d %s inside this cycle in all; --json lists them)", c.EdgesTotal, inside)
		}
	}
	b.hint(r.Hint)
	return b.String()
}

// Hubs は呼び出し元の多い関数と、呼び出し先の多い関数の順位。
func Hubs(r engine.HubsResult) string {
	var b buf
	b.line("hubs under %s: %d function(s) in %d file(s), %s", r.Scope, r.Funcs, r.Files, r.Elapsed)
	if r.Trivial > 0 {
		b.line("left out %d common primitive(s) (locks, memcpy, printk, ...)", r.Trivial)
	}
	list := func(title string, rows []engine.HubFunc, main func(engine.HubFunc) int, other string, second func(engine.HubFunc) int) {
		b.line("%s", title)
		if len(rows) == 0 {
			b.line("  (none)")
			return
		}
		width := 0
		for _, h := range rows {
			width = max(width, len(h.Func))
		}
		for _, h := range rows {
			b.line("  %5d  %-*s  %s  (%s %d)", main(h), width, h.Func, loc(h.File, h.Line), other, second(h))
		}
	}
	callers := func(h engine.HubFunc) int { return h.Callers }
	callees := func(h engine.HubFunc) int { return h.Callees }
	list("most callers (distinct functions calling it):", r.ByCallers, callers, "calls", callees)
	list("most callees (distinct functions it calls):", r.ByCallees, callees, "called by", callers)
	b.hint(r.Hint)
	return b.String()
}

// HeaderHubs は多くの翻訳単位が取り込むヘッダーの順位。
func HeaderHubs(r engine.HeaderHubsResult) string {
	var b buf
	b.line("headers most included by the %d source file(s) under %s: %d header(s) reached, %s", r.Sources, r.Scope, r.Total, r.Elapsed)
	if len(r.Headers) == 0 {
		b.line("  (none)")
	} else {
		b.line("  sources  direct  header")
		for _, h := range r.Headers {
			b.line("  %7d  %6d  %s", h.Sources, h.Direct, h.File)
		}
	}
	b.hint(r.Hint)
	return b.String()
}

// Locks は関数の中のロックを取る・放す所、持って呼んでいる所、持ったまま抜ける所。
func Locks(r engine.LocksResult) string {
	var b buf
	b.line("locks in %s  %s-%d", r.Func, loc(r.File, r.Line), r.End)
	if r.Locked {
		b.line("the name ends in _locked: the caller is expected to hold the lock")
	}
	b.line("acquire / release (%d):", len(r.Ops))
	if len(r.Ops) == 0 {
		b.line("  (none seen)")
	}
	for _, o := range r.Ops {
		g := ""
		if o.Guessed {
			g = "  [guessed from the name]"
		}
		if o.Returned {
			g = "  [" + o.Func + " returns it locked]"
		}
		b.line("  %5d %-11s %s  %s%s", o.Line, o.Op, o.Lock, clip(o.Text, 80), g)
	}
	if len(r.Calls) > 0 {
		b.line("calls with a lock held (? = on some paths only):")
		for i, c := range r.Calls {
			if i == maxRows*2 {
				b.line("  ... %d more (use --json)", len(r.Calls)-i)
				break
			}
			h := strings.Join(c.Held, ", ")
			if len(c.Held) == 0 {
				h = "none seen"
			}
			mark := ""
			if strings.HasSuffix(c.Func, "_locked") {
				mark = "  [expects a lock held]"
			}
			b.line("  %5d %s  held: %s%s", c.Line, c.Func, h, mark)
		}
	}
	if len(r.Exits) == 0 {
		b.line("exits leaving a lock held: none of %d", r.Returns)
	} else {
		b.line("exits leaving a lock held (%d of %d; ? = on some paths only):", len(r.Exits), r.Returns)
		for _, x := range r.Exits {
			b.line("  %5d %-6s %s  %s", x.Line, x.Kind, strings.Join(x.Held, ", "), clip(x.Text, 60))
		}
	}
	if len(r.Unheld) > 0 {
		b.line("releases of a lock not taken on the path (taken by a caller, or by a callee not recognized?):")
		for _, u := range r.Unheld {
			m := ""
			if u.Maybe {
				m = "  [on some paths only]"
			}
			b.line("  %5d %s  %s%s", u.Line, u.Lock, clip(u.Text, 80), m)
		}
	}
	if r.BackGoto {
		b.line("a backward goto (retry loop) was not followed")
	}
	if r.Capped {
		b.line("too many path states: some paths were dropped")
	}
	b.line("note: %s", r.Note)
	b.hint(r.Hint)
	return b.String()
}

// hookSitesShown は 1 つのフックについて、種類ごとに並べる行の数（--json で全部取れる）。
const hookSitesShown = 5

// Hooks は関数ポインタの変数ごとに、宣言・呼ぶ所・入れる所・前の値を取る所。
func Hooks(r engine.HooksResult) string {
	var b buf
	b.line("function-pointer variables declared under %s: %d used, %d never used, %s", r.Scope, len(r.Hooks), len(r.Unused), r.Elapsed)
	site := func(kind string, s engine.HookSite, extra string) {
		fn := ""
		if s.Func != "" {
			fn = " [" + s.Func + "]"
		}
		b.line("    %-6s %s%s  %s%s%s%s", kind, loc(s.File, s.Line), fn, clip(s.Text, 100), extra, when(s.When), cond(s.Cond))
	}
	list := func(kind string, xs []engine.HookSite, total int, extra func(engine.HookSite) string) {
		for i, s := range xs {
			if i == hookSitesShown {
				break
			}
			site(kind, s, extra(s))
		}
		if total > min(len(xs), hookSitesShown) {
			b.line("    (+%d more %s)", total-min(len(xs), hookSitesShown), kind)
		}
	}
	for i, h := range r.Hooks {
		if i == maxRows {
			b.more(i, len(r.Hooks))
			break
		}
		static := ""
		if h.Static {
			static = " static"
		}
		b.line("%s  %s%s  %s  (called %d, set %d, saved %d, other uses %d)", h.Name, h.Type, static, loc(h.File, h.Line), h.NCalls, h.NSets, h.NSaves, h.Uses)
		for _, d := range h.Decls {
			b.line("    extern %s", loc(d.File, d.Line))
		}
		none := func(engine.HookSite) string { return "" }
		list("called", h.Calls, h.NCalls, none)
		list("set", h.Sets, h.NSets, none)
		list("saved", h.Saves, h.NSaves, func(s engine.HookSite) string { return "  (previous value kept in " + s.Value + ")" })
	}
	if len(r.Unused) > 0 {
		names := r.Unused
		more := ""
		if len(names) > maxRows {
			more = fmt.Sprintf(" (+%d more)", len(names)-maxRows)
			names = names[:maxRows]
		}
		b.line("declared but not used anywhere in the tree: %s%s", strings.Join(names, ", "), more)
	}
	b.hint(r.Hint)
	return b.String()
}

// Raises はエラーを出す所を重さごとに、起点からの呼び出しの並びを付けて出す。
func Raises(r engine.RaisesResult) string {
	var b buf
	b.line("error sites reachable from %s (%s), %d callee level(s): %d site(s) in %d function(s) read, %s",
		r.Func, loc(r.File, r.Line), r.Depth, r.Total, r.Funcs, r.Elapsed)
	for _, g := range r.Groups {
		b.line("%s (%d):", g.Level, len(g.Sites))
		for i, s := range g.Sites {
			// 1 つの重さ（数十の Assert）で、ほかの重さが隠れないように。重さを選んで
			// 聞かれたら切らない（切った行の勧める --level がそれなので）
			if i == raisesPerLevel && !r.Filtered {
				b.line("  ... %d more %s site(s) (--level %q lists them all)", len(g.Sites)-i, g.Level, g.Level)
				break
			}
			lv := ""
			if s.LevelFrom != "" {
				lv = " level=" + s.LevelFrom
			}
			b.line("  %s  %s  %s%s%s%s", loc(s.File, s.Line), s.Func, clip(s.Text, 100), lv, when(s.When), cond(s.Cond))
			if len(s.Via) > 0 {
				var hops []string
				for _, h := range s.Via {
					hop := h.Func + ":" + strconv.Itoa(h.Line)
					if h.Through != "" {
						hop += " through " + h.Through
					}
					hops = append(hops, hop)
				}
				b.line("      via %s > %s", strings.Join(hops, " > "), s.Func)
			}
		}
	}
	b.hint(r.Hint)
	return b.String()
}

const raisesPerLevel = 20

// Exits は関数の return と goto、ラベルごとの後始末、解放を通らないように見える道を出す。
func Exits(r engine.ExitsResult) string {
	var b buf
	b.line("exits of %s (%s-%d): %d exit(s), %d label(s)", r.Func, loc(r.File, r.Line), r.End, len(r.Exits), len(r.Labels))
	// 答えの要（解放せずに出るかもしれない道）を先に書く。一覧の後に置くと --max-chars で切れる
	if len(r.Acquires) > 0 {
		if len(r.Leaks) == 0 {
			b.line("paths that skip a release: none seen")
		} else {
			// 同じ確保の同じ行き先は 1 行にまとめる（13 の goto が同じ後始末へ行く、など）
			type key struct {
				to, call, v, rel string
				acq              int
			}
			var order []key
			exits := map[key][]string{}
			for _, l := range r.Leaks {
				to := l.Kind
				if l.Label != "" {
					to = "goto " + l.Label
				}
				k := key{to, l.Call, l.Var, l.Release, l.Acquire}
				if _, ok := exits[k]; !ok {
					order = append(order, k)
				}
				exits[k] = append(exits[k], strconv.Itoa(l.Exit))
			}
			b.line("paths that may leave without the release (heuristic): %d", len(r.Leaks))
			for _, k := range order {
				at := exits[k]
				where := at[0]
				if len(at) > 1 {
					shown := at
					if len(shown) > 6 {
						shown = append(append([]string{}, at[:6]...), "...")
					}
					where = strings.Join(shown, ",") + " (" + strconv.Itoa(len(at)) + " exits)"
				}
				v := ""
				if k.v != "" {
					v = " " + k.v
				}
				b.line("  %s %s: after %s%s at %d, no %s", where, k.to, k.call, v, k.acq, k.rel)
			}
		}
	}
	var prev whenPrev
	for i, x := range r.Exits {
		if i == maxRows {
			b.more(i, len(r.Exits))
			break
		}
		in := ""
		if x.InLabel != "" {
			in = "  (under " + x.InLabel + ")"
		}
		b.line("  %5d %s%s%s%s", x.Line, clip(x.Text, 90), in, prev.next(x.Line, x.When), cond(x.Cond))
	}
	for _, lb := range r.Labels {
		var from []string
		for _, l := range lb.Gotos {
			from = append(from, strconv.Itoa(l))
		}
		src := "no goto"
		if len(from) > 0 {
			src = "goto at " + strings.Join(from, ",")
		}
		if lb.FromAbove {
			src += "; also falls in from the code above"
		}
		b.line("label %s (line %d): %s", lb.Name, lb.Line, src)
		if lb.Comment != "" {
			b.line("  /* %s */", lb.Comment)
		}
		for _, s := range lb.Stmts {
			b.line("  %5d %s", s.Line, clip(s.Text, 110))
		}
		if lb.More > 0 {
			b.line("  ... %d more line(s)", lb.More)
		}
		if lb.FallsTo != "" {
			b.line("  -> falls through to %s", lb.FallsTo)
		}
	}
	if len(r.Acquires) > 0 {
		b.line("acquires checked:")
		var aprev whenPrev
		for _, a := range r.Acquires {
			v := ""
			if a.Var != "" {
				v = " " + a.Var
			}
			kept := ""
			if a.KeptIn != "" {
				kept = "; kept in " + a.KeptIn + ", not flagged once stored"
			}
			b.line("  %5d %s%s (released by %s%s)%s", a.Line, a.Call, v, strings.Join(a.Release, "|"), kept, aprev.next(a.Line, a.When))
		}
		b.line("note: %s", r.Note)
	} else if len(r.Exits) > 1 || len(r.Labels) > 0 {
		b.line("paths that skip a release: no acquire from the pair table here (add one with --pair ACQ:REL)")
	}
	b.hint(r.Hint)
	return b.String()
}

// tableNotes は impact が関数の入った表について辿らなかったもの（別のメンバーを通す使用、
// 名前だけの使用）と、呼ぶ所が無かったメンバーを書く。
func tableNotes(b *buf, notes []engine.TableNote) {
	for _, n := range notes {
		members := make([]string, len(n.Members))
		for i, m := range n.Members {
			members[i] = "." + m[strings.LastIndex(m, ".")+1:]
		}
		at := n.File
		if n.Line > 0 {
			at = loc(n.File, n.Line)
		}
		for _, m := range n.NoCalls {
			b.line("[called through %s: no call site in the tree] table %s %s holds it; the caller is outside the tree, or calls through a copy of the pointer kept elsewhere", m, n.Table, at)
		}
		var skipped []string
		if n.OtherMembers > 0 {
			skipped = append(skipped, fmt.Sprintf("%d use(s) through other members", n.OtherMembers))
		}
		if n.Other > 0 {
			skipped = append(skipped, fmt.Sprintf("%d use(s) of the table itself (address, compare, size, passed on; calls through it are found by member type)", n.Other))
		}
		if len(skipped) == 0 {
			continue
		}
		b.line("table %s %s: followed only calls through %s; not followed: %s", n.Table, at, strings.Join(members, ", "), strings.Join(skipped, ", "))
		for _, s := range n.OtherAt {
			b.line("  %s", clip(s, 140))
		}
		if n.Other > len(n.OtherAt) {
			b.more(len(n.OtherAt), n.Other)
		}
	}
}
