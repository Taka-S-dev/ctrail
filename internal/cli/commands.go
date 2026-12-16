package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/progresswin"
	"github.com/Taka-S-dev/ctrail/internal/render"
)

func cmdStatus(ctx context.Context, c *call) error {
	coverage := c.fs.Bool("coverage", false, "also count the source-like files (.c .h .y .l .pc .pgc .inc .def ...) that the gtags and ctags indexes leave out, per extension and top directory")
	watch := c.fs.Bool("watch", false, "keep showing the progress of index builds at the root (run by anyone: an agent, the MCP server, another terminal) until stopped")
	untilDone := c.fs.Bool("until-done", false, "with --watch: stop when the current build ends (a failed or stopped build waits for Enter)")
	since := c.fs.Int64("since", 0, "with --watch: ignore builds started before this Unix time in milliseconds")
	if err := c.parse(); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if *watch {
		o := watchOptions{untilDone: *untilDone, hold: 3 * time.Second}
		if *since > 0 {
			o.since = time.UnixMilli(*since)
		}
		return watchIndex(ctx, e.Root, c.out, isTerminal(c.out), o)
	}
	s := e.Status()
	if *coverage {
		cov := e.IndexCoverage(ctx)
		s.Coverage = &cov
	}
	return c.emit(s, func() string { return render.Status(s) })
}

func cmdIndex(ctx context.Context, c *call) error {
	update := c.fs.Bool("update", false, "update the gtags index incrementally instead of rebuilding it")
	onlyG := c.fs.Bool("gtags", false, "only the gtags index")
	onlyC := c.fs.Bool("ctags", false, "only the ctags index")
	if err := c.parse(); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	opt := engine.IndexOptions{Gtags: !*onlyC || *onlyG, Ctags: !*onlyG || *onlyC, Update: *update}
	pp := newIndexPrinter(os.Stderr)
	// 人が端末で打ったときは、その画面に進み具合が出る。エージェントやパイプが動かすときは、
	// 人が様子を見られるよう、進み具合の窓を開く（開けなければ何もしない）
	if !pp.tty {
		progresswin.Open(e.Root, time.Now())
	}
	r := e.Index(ctx, opt, pp.update)
	pp.close()
	files := e.CountSourceFiles()
	r.Files = &files
	if err := c.emit(r, func() string { return render.Index(r) }); err != nil {
		return err
	}
	for _, s := range r.Steps {
		if !s.OK {
			return errors.New(s.Index + " failed")
		}
	}
	return nil
}

func cmdDef(ctx context.Context, c *call) error {
	file := c.fs.String("file", "", "the file you are reading; definitions near it rank first")
	dir := c.fs.String("dir", "", "only definitions under this directory")
	info := c.fs.Bool("info", false, "add each function's full signature and the comment above it (a #define's full text)")
	at := c.fs.String("at", "", "FILE:LINE where the name is used: a parameter or local there wins, then definitions in that file")
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "def NAME... [--file F] [--dir D] [--info]"); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	*file, *dir, *at = c.localPath(*file), c.localPath(*dir), c.localLoc(*at, true)
	if *at != "" {
		af, al, _ := splitLoc(*at)
		if al < 1 {
			return usageError("def NAME --at FILE:LINE")
		}
		var rs []engine.DefResult
		for _, w := range c.pos {
			r, err := e.DefinitionAt(ctx, w, af, al)
			if err != nil {
				return err
			}
			rs = append(rs, r)
		}
		if *info {
			e.AddInfo(rs)
		}
		if len(rs) == 1 {
			r := rs[0]
			return c.emitList(*format, r, func() string { return render.Definition(r) })
		}
		return c.emitList(*format, rs, func() string { return render.Definitions(rs) })
	}
	if len(c.pos) == 1 {
		r, err := e.Definition(ctx, c.pos[0], *file, *dir)
		if err != nil {
			return err
		}
		if *info {
			rs := []engine.DefResult{r}
			e.AddInfo(rs)
			r = rs[0]
		}
		return c.emitList(*format, r, func() string { return render.Definition(r) })
	}
	rs := e.Definitions(ctx, c.pos, *file, *dir)
	if *info {
		e.AddInfo(rs)
	}
	return c.emitList(*format, rs, func() string { return render.Definitions(rs) })
}

func cmdSym(ctx context.Context, c *call) error {
	kind := c.choiceFlag("kind", "", "only this kind: func, define, typedef, struct, enum, enum_member, member, var, union", false,
		"func", "define", "typedef", "struct", "enum", "enum_member", "member", "var", "union")
	cs := c.fs.Bool("case", false, "case-sensitive (default: ignore case)")
	limit := c.fs.Int("limit", 50, "most results (max 200)")
	path := c.fs.String("path", "", "only symbols whose path contains this")
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "sym PATTERN [--kind K] [--case] [--limit N] [--path P]"); err != nil {
		return err
	}
	if _, err := regexp.Compile(c.pos[0]); err != nil {
		return c.badArg("invalid pattern: " + err.Error())
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	r, err := e.SymbolSearch(ctx, c.pos[0], *kind, *cs, *limit, *path)
	if err != nil {
		return err
	}
	c.clampNote("limit", min(*limit, engine.SymMaxLimit))
	return c.emitList(*format, r, func() string { return render.SymbolSearch(r) })
}

func cmdSearch(ctx context.Context, c *call) error {
	o := engine.SearchOptions{}
	c.fs.StringVar(&o.Dir, "dir", "", "only under this directory")
	c.fs.StringVar(&o.Glob, "glob", "", "only files matching this glob (e.g. '*.c', '!test/**')")
	c.fs.BoolVar(&o.Case, "case", false, "case-sensitive (default: ignore case unless the pattern has an upper-case letter)")
	c.fs.BoolVar(&o.Word, "word", false, "whole words only")
	c.fs.BoolVar(&o.Regex, "regex", false, "the pattern is a regular expression (default: literal text)")
	c.fs.StringVar(&o.Encoding, "enc", "", "force the source encoding: sjis, euc-jp, utf-16le, utf-16be")
	c.fs.IntVar(&o.Context, "context", 0, "lines of context around each hit (0-8)")
	c.fs.IntVar(&o.Limit, "limit", 100, "most hits (0 = all)")
	c.fs.IntVar(&o.Offset, "offset", 0, "skip this many hits (paging)")
	group := c.choiceFlag("group", "", "count the hits per func, file or dir instead of listing them (all hits are counted; --limit caps the groups shown)", false, "func", "file", "dir")
	files := c.fs.Bool("files", false, "list only the files with their hit counts (--group file without the first hit)")
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "search PATTERN [flags]"); err != nil {
		return err
	}
	o.Pattern = c.pos[0]
	e, err := c.engine()
	if err != nil {
		return err
	}
	o.Dir = c.localPath(o.Dir)
	if *group != "" || *files {
		by := *group
		if *files {
			by = "file"
		}
		r, err := e.SearchGroups(ctx, o, by, o.Limit, !*files)
		if err != nil {
			return err
		}
		return c.emitList(*format, r, func() string { return render.SearchGroups(r) })
	}
	c.clampNote("context", min(o.Context, engine.SearchMaxContext))
	r, err := e.Search(ctx, o)
	if err != nil {
		return err
	}
	return c.emitList(*format, r, func() string { return render.Search(r) })
}

func cmdRefs(ctx context.Context, c *call) error {
	o := engine.RefOptions{}
	c.fs.StringVar(&o.Dir, "dir", "", "only under this directory")
	c.fs.IntVar(&o.Limit, "limit", 100, "most references")
	c.fs.BoolVar(&o.Assign, "assign", false, "only lines that write NAME (=, +=, ++, WRITE_ONCE, atomic_set, memcpy, macros that write it, ...)")
	c.fs.BoolVar(&o.Read, "read", false, "only lines that read NAME (x++ and x += 1 read and write, &x takes the address); each line is marked")
	c.fs.StringVar(&o.Filter, "filter", "", "narrow before the cap: space = AND, -word excludes, path:x matches the path")
	c.choiceVar(&o.Group, "group", "", "count per value, func or file instead of listing; two levels like value,func", true, "value", "func", "file")
	c.fs.IntVar(&o.Sample, "sample", 1, "locations to show per group (0-2)")
	c.fs.StringVar(&o.Type, "type", "", "only uses as a member of this struct or typedef (follows each receiver's type)")
	c.fs.BoolVar(&o.Global, "global", false, "only uses as a variable, leaving out struct members of the same name")
	c.fs.BoolVar(&o.Held, "held", false, "mark each line with the locks held there (read inside the function, as `locks` does; asserted locks included)")
	c.fs.StringVar(&o.Receiver, "receiver", "", "only member uses through this receiver expression (MyProc keeps MyProc->x and MyProc->sub.x, not w->x or MyProc->next->x; with --assign/--read the written/read use decides; a trailing * matches a prefix)")
	prof := c.profileFlags()
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "refs NAME [flags]"); err != nil {
		return err
	}
	if o.Limit < 0 {
		return c.badArg("--limit must be 0 or more")
	}
	o.Word = c.pos[0]
	e, err := c.engine()
	if err != nil {
		return err
	}
	o.Dir = c.localPath(o.Dir)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	if o.Group != "" {
		r, err := e.GroupReferences(ctx, o)
		if err != nil {
			return err
		}
		return c.emitList(*format, r, func() string { return render.GroupedReferences(r) })
	}
	r, err := e.References(ctx, o)
	if err != nil {
		return err
	}
	return c.emitList(*format, r, func() string { return render.References(r) })
}

func cmdCallers(ctx context.Context, c *call) error {
	depth := c.fs.Int("depth", 1, "levels to walk up (1-5)")
	dir := c.fs.String("dir", "", "only callers under this directory")
	glob := c.fs.String("glob", "", "only callers in files matching this glob")
	arg := c.fs.Int("arg", 0, "show what each call passes as its N-th argument (1-based), with counts per value")
	held := c.fs.Bool("held", false, "show the locks each caller holds at the call line (a heuristic: see `locks`)")
	value := c.fs.String("value", "", "with --arg: keep only calls whose argument matches this (text, a regex, or the same macro value)")
	group := c.fs.String("group", "", "count the direct calls per func, file or dir instead of listing them")
	format := c.graphFlag()
	prof := c.profileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "callers NAME [--depth N] [--dir D] [--glob G] [--arg N [--value V]] [--held] [--group func|file|dir]"); err != nil {
		return err
	}
	if err := render.CheckCallersGroup(*group); err != nil {
		return usageError("callers NAME --group func|file|dir")
	}
	switch {
	case *depth < 1:
		return c.badArg("--depth must be 1 or more")
	case *arg < 0 || *arg == 0 && c.flagGiven("arg"):
		return c.badArg("--arg counts arguments from 1")
	case *value != "" && *arg == 0:
		return c.badArg("--value needs --arg N (the argument to compare)")
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	*dir = c.localPath(*dir)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.CallersWith(ctx, engine.CallersOptions{Word: c.pos[0], Dir: *dir, Glob: *glob, Depth: *depth, Arg: *arg, Value: *value, Held: *held, All: *group != ""})
	if err != nil {
		return err
	}
	c.clampNote("depth", r.Depth)
	return c.emitGraph(*format, r, func() string { return render.CallersBy(r, *group) }, func(f string) string { return render.CallersGraph(r, f) })
}

// funcTarget は NAME か FILE:LINE を受け取る。
func funcTarget(arg string) (word, file string, line int) {
	if f, l, _ := splitLoc(arg); l > 0 {
		return "", f, l
	}
	return arg, "", 0
}

func cmdCallees(ctx context.Context, c *call) error {
	o := engine.CalleesOptions{}
	c.fs.IntVar(&o.Depth, "depth", 1, "levels to walk down (1-5)")
	all := c.fs.Bool("all", false, "keep macros, types and members instead of listing them as excluded")
	c.fs.IntVar(&o.Preview, "preview", 0, "show the first N lines of each callee worth following")
	c.fs.BoolVar(&o.Info, "info", false, "add the signature of each callee worth following")
	format := c.graphFlag()
	prof := c.profileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "callees NAME|FILE:LINE|FILE:START-END [--depth N] [--all] [--preview N]"); err != nil {
		return err
	}
	o.Word, o.File, o.Line = funcTarget(c.pos[0])
	if _, _, end := splitLoc(c.pos[0]); end > o.Line {
		o.EndLine = end
	}
	o.KeepMacros, o.KeepTypes = *all, *all
	e, err := c.engine()
	if err != nil {
		return err
	}
	if err := c.checkLine(e, c.pos[0]); err != nil {
		return err
	}
	o.File = c.localPath(o.File)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.Callees(ctx, o)
	if err != nil {
		return err
	}
	c.clampNote("depth", r.Depth)
	return c.emitGraph(*format, r, func() string { return render.Callees(r) }, func(f string) string { return render.CalleesGraph(r, f) })
}

func cmdPath(ctx context.Context, c *call) error {
	depth := c.fs.Int("depth", 4, "most hops between the two (max 10)")
	dir := c.fs.String("dir", "", "only through code under this directory")
	all := c.fs.Bool("all", false, "several paths that differ in at least one function, shortest first")
	most := c.fs.Int("max", 3, "with --all: most paths to return (max 10)")
	c.fs.IntVar(most, "limit", 3, "same as --max")
	format := c.graphFlag()
	prof := c.profileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(2, "path FROM TO [--depth N] [--dir D] [--all [--max K]]"); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	*dir = c.localPath(*dir)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	if *all {
		r, err := e.PathAll(ctx, c.pos[0], c.pos[1], *depth, *dir, *most)
		if err != nil {
			return err
		}
		return c.emitGraph(*format, r, func() string { return render.Paths(r) }, func(f string) string { return render.PathsGraph(r, f) })
	}
	r, err := e.Path(ctx, c.pos[0], c.pos[1], *depth, *dir)
	if err != nil {
		return err
	}
	return c.emitGraph(*format, r, func() string { return render.Path(r) }, func(f string) string { return render.PathGraph(r, f) })
}

func cmdImpact(ctx context.Context, c *call) error {
	o := engine.ImpactOptions{}
	c.fs.IntVar(&o.Depth, "depth", 3, "levels of callers to follow (1-6)")
	c.fs.StringVar(&o.Dir, "dir", "", "only under this directory")
	c.fs.IntVar(&o.Limit, "limit", 200, "stop after this many functions")
	c.fs.StringVar(&o.Type, "type", "", "for a struct member: only its uses as a member of this struct or typedef")
	signature := c.fs.Bool("signature", false, "list what has to change with a change of NAME's signature: declarations, every call with its argument count, places that store it, function-pointer types that match, macros")
	diff := c.fs.String("diff", "", "a unified diff (git diff, svn diff, diff -u) to start from instead of NAME; - reads it from stdin")
	format := c.graphFlag()
	prof := c.profileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	if *diff != "" {
		// 差分と名前の両方を渡されたら、どちらかを黙って捨てずに使い方の誤りにする
		if len(c.pos) > 0 {
			return usageError("impact NAME or impact --diff FILE, not both (got " + strings.Join(c.pos, " ") + ")")
		}
		var b []byte
		var err error
		if *diff == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(*diff)
		}
		if err != nil {
			return err
		}
		e, err := c.engine()
		if err != nil {
			return err
		}
		o.Dir = c.localPath(o.Dir)
		if ctx, err = c.withProfile(ctx, e, prof); err != nil {
			return err
		}
		// 段の数え方と既定は impact NAME と同じ（起点ごとに同じ辿り方をする）
		r, err := e.DiffImpact(ctx, engine.DiffImpactOptions{Diff: string(b), Depth: o.Depth, Dir: o.Dir})
		if err != nil {
			return err
		}
		return c.emit(r, func() string { return render.DiffImpact(r) })
	}
	if err := c.need(1, "impact NAME|--diff FILE [--signature] [--depth N] [--dir D] [--limit N]"); err != nil {
		return err
	}
	o.Word = c.pos[0]
	e, err := c.engine()
	if err != nil {
		return err
	}
	o.Dir = c.localPath(o.Dir)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	if *signature {
		r, err := e.SignatureImpact(ctx, o.Word, o.Dir)
		if err != nil {
			return err
		}
		return c.emit(r, func() string { return render.SignatureImpact(r) })
	}
	r, err := e.Impact(ctx, o)
	if err != nil {
		return err
	}
	c.clampNote("depth", min(o.Depth, engine.ImpactMaxDepth))
	return c.emitGraph(*format, r, func() string { return render.Impact(r) }, func(f string) string { return render.ImpactGraph(r, f) })
}

func cmdBody(ctx context.Context, c *call) error {
	o := engine.BodyOptions{}
	at := c.fs.String("at", "", "only the switch cases containing these lines (comma-separated)")
	c.fs.StringVar(&o.Containing, "containing", "", "only the switch cases mentioning this text")
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "body NAME|FILE:LINE [--at L,L] [--containing W]"); err != nil {
		return err
	}
	// body は 1 行を囲む関数を読む。FILE:A-B の B を黙って捨てずに、行の範囲は read へ案内する
	if f, _, end := splitLoc(c.pos[0]); end > 0 {
		return usageError("body NAME|FILE:LINE (one line: the function around it); to read lines A-B use `ctrail read " + f + ":A-B`")
	}
	o.Word, o.File, o.Line = funcTarget(c.pos[0])
	if *at != "" {
		lines, err := parseInts(*at)
		if err != nil {
			return err
		}
		o.At = lines
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if err := c.checkLine(e, c.pos[0]); err != nil {
		return err
	}
	o.File = c.localPath(o.File)
	r, err := e.FuncBody(ctx, o)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Body(r) })
}

func cmdRaises(ctx context.Context, c *call) error {
	o := engine.RaisesOptions{}
	c.fs.IntVar(&o.Depth, "depth", 2, "levels of callees to walk down (1-5)")
	level := c.fs.String("level", "", "only these levels (comma-separated: ERROR, FATAL, PANIC, BUG, WARN, abort, ...)")
	prof := c.markProfileFlags()
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "raises NAME|FILE:LINE [--depth N] [--level L[,L]]"); err != nil {
		return err
	}
	o.Word, o.File, o.Line = funcTarget(c.pos[0])
	if *level != "" {
		o.Level = []string{*level}
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if err := c.checkLine(e, c.pos[0]); err != nil {
		return err
	}
	o.File = c.localPath(o.File)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.Raises(ctx, o)
	if err != nil {
		return err
	}
	c.clampNote("depth", r.Depth)
	return c.emitList(*format, r, func() string { return render.Raises(r) })
}

func cmdExits(ctx context.Context, c *call) error {
	o := engine.ExitsOptions{}
	pair := c.fs.String("pair", "", "more acquire:release pairs to check (comma-separated; * matches the same stem on both sides, a|b lists names)")
	prof := c.markProfileFlags()
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "exits NAME|FILE:LINE [--pair ACQ:REL[,..]]"); err != nil {
		return err
	}
	o.Word, o.File, o.Line = funcTarget(c.pos[0])
	if *pair != "" {
		o.Pairs = strings.Split(*pair, ",")
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if err := c.checkLine(e, c.pos[0]); err != nil {
		return err
	}
	o.File = c.localPath(o.File)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.Exits(ctx, o)
	if err != nil {
		return err
	}
	return c.emitList(*format, r, func() string { return render.Exits(r) })
}

func cmdSymbols(_ context.Context, c *call) error {
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "symbols FILE"); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	c.pos[0] = c.localPath(c.pos[0])
	r, err := e.Symbols(c.pos[0])
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Symbols(r) })
}

func cmdRead(_ context.Context, c *call) error {
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "read FILE[:START[-END]]"); err != nil {
		return err
	}
	file, start, end := splitLoc(c.pos[0])
	if start > 0 && end == 0 {
		end = start + 39 // 行だけなら 40 行
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	file = c.localPath(file)
	r, err := e.Read(file, start, end)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Read(r) })
}

func cmdIfdef(ctx context.Context, c *call) error {
	prof := c.markProfileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "ifdef FILE:LINE"); err != nil {
		return err
	}
	file, line, _ := splitLoc(c.pos[0])
	if line < 1 {
		return usageError("ifdef FILE:LINE")
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if err := c.checkLine(e, c.pos[0]); err != nil {
		return err
	}
	file = c.localPath(file)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.Ifdef(ctx, file, line)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Ifdef(r) })
}

func cmdStates(ctx context.Context, c *call) error {
	dir := c.fs.String("dir", "", "only under this directory (use it when the name is shared by unrelated variables)")
	glob := c.fs.String("glob", "", "only files matching this glob")
	typ := c.fs.String("type", "", "the variable is a member of this struct or typedef: leave out same-named members of other structs")
	format := c.graphFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "states VAR [--dir D] [--glob G] [--type T]"); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	*dir = c.localPath(*dir)
	r, err := e.StatesOf(ctx, c.pos[0], *typ, *dir, *glob)
	if err != nil {
		return err
	}
	return c.emitGraph(*format, r, func() string { return render.States(r) }, func(f string) string { return render.StatesGraph(r, f) })
}

func cmdStructure(ctx context.Context, c *call) error {
	c.dirAlias()
	top := c.fs.Int("top", 0, "rows per list (default 40 edges; 100 symbols with --from/--to)")
	c.fs.IntVar(top, "limit", 0, "same as --top")
	build := c.fs.Bool("build", false, "build the map (reads the whole gtags index)")
	depth := c.fs.Int("depth", 0, "fold the whole-tree map at this directory depth (0 = automatic)")
	files := c.fs.Bool("files", false, "with FOCUS: list the files inside it one by one")
	from := c.fs.String("from", "", "with --to: the symbols that make up one from>to edge of the map")
	to := c.fs.String("to", "", "the other end of the edge given with --from")
	if err := c.parse(); err != nil {
		return err
	}
	o := engine.StructureOptions{Top: *top, Depth: *depth, Files: *files, From: *from, To: *to}
	if len(c.pos) > 0 {
		o.Focus = c.pos[0]
	}
	if err := c.scopeFlag(&o.Focus); err != nil {
		return err
	}
	if len(c.pos) > 1 {
		return usageError("structure [FOCUS] [--depth N] [--files] [--from A --to B]: one FOCUS only (got " + strings.Join(c.pos, " ") + ")")
	}
	// 組み合わせの誤りは地図を作る前に断る（--build で 1 分待たせてから断らない）
	if err := engine.CheckStructureOptions(o); err != nil {
		return usageError("structure [FOCUS] [--depth N] [--files] [--from A --to B]: " + err.Error())
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	o.Focus = c.localPath(o.Focus)
	if *build {
		if err := e.BuildStructure(ctx, func(s string) { fmt.Fprintln(os.Stderr, s) }); err != nil {
			return err
		}
	}
	r, err := e.StructureWith(ctx, o)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Structure(r) })
}

func cmdMCP(ctx context.Context, c *call) error {
	if err := c.parse(); err != nil {
		return err
	}
	if MCPServe == nil {
		return errors.New("this build has no MCP server")
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	return MCPServe(ctx, e.Root)
}

func cmdMembers(ctx context.Context, c *call) error {
	o := engine.MembersOptions{}
	c.fs.BoolVar(&o.Layout, "layout", false, "estimate each member's offset and size (natural alignment; stops at a member of unknown size)")
	c.choiceVar(&o.ABI, "abi", "lp64", "ABI for --layout: lp64 (64-bit Linux/macOS), ilp32 (32-bit x86), llp64 (64-bit Windows)", false, "lp64", "ilp32", "llp64")
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "members TYPE"); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	o.Type = strings.Join(c.pos, " ")
	r, err := e.MembersWith(ctx, o)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Members(r) })
}

func cmdTypeOf(ctx context.Context, c *call) error {
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(2, "typeof FILE:LINE EXPR"); err != nil {
		return err
	}
	file, line, _ := splitLoc(c.pos[0])
	if line < 1 {
		return usageError("typeof FILE:LINE EXPR")
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	file = c.localPath(file)
	r, err := e.TypeOf(ctx, file, line, strings.Join(c.pos[1:], ""))
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.TypeOf(r) })
}

func cmdTargets(ctx context.Context, c *call) error {
	o := engine.TargetsOptions{}
	c.fs.StringVar(&o.Struct, "type", "", "only members of this struct or typedef")
	c.fs.StringVar(&o.Dir, "dir", "", "only assignments under this directory")
	if err := c.parse(); err != nil {
		return err
	}
	const use = "targets MEMBER|FILE:LINE [MEMBER] [--type T] [--dir D]"
	if err := c.need(1, use); err != nil {
		return err
	}
	if file, line, _ := splitLoc(c.pos[0]); line > 0 {
		o.File, o.Line = file, line
		if len(c.pos) > 1 {
			o.Member = c.pos[1]
		}
	} else {
		o.Member = c.pos[0]
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	o.File, o.Dir = c.localPath(o.File), c.localPath(o.Dir)
	r, err := e.Targets(ctx, o)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Targets(r) })
}

func cmdIncludes(reverse bool) func(context.Context, *call) error {
	return func(ctx context.Context, c *call) error {
		def := 1
		name := "includes"
		if reverse {
			def, name = 3, "includers"
		}
		if reverse {
			def = 0
		}
		depth := c.fs.Int("depth", def, "levels to follow (includes: max 6; includers: default 0 walks until nothing new appears, up to 30)")
		var sources, count *bool
		var dir *string
		if reverse {
			sources = c.fs.Bool("sources", false, "list only the source files (.c, .cpp, ...) reached; the counts stay for all files")
			count = c.fs.Bool("count", false, "print only the numbers (files and source files, per level)")
			dir = c.fs.String("dir", "", "list only the files under this directory; the counts stay for all files")
		}
		format := c.graphFlag()
		if err := c.parse(); err != nil {
			return err
		}
		if err := c.need(1, name+" FILE [--depth N]"+map[bool]string{true: " [--sources] [--dir D] [--count]"}[reverse]); err != nil {
			return err
		}
		e, err := c.engine()
		if err != nil {
			return err
		}
		c.pos[0] = c.localPath(c.pos[0])
		if dir != nil {
			*dir = c.localPath(*dir)
		}
		var r engine.IncludesResult
		if reverse {
			r, err = e.IncludersWith(ctx, engine.IncludersOptions{File: c.pos[0], Depth: *depth, Sources: *sources, Dir: *dir, Count: *count})
		} else {
			r, err = e.Includes(ctx, c.pos[0], *depth)
		}
		if err != nil {
			return err
		}
		return c.emitGraph(*format, r, func() string { return render.Includes(r) }, func(f string) string { return render.IncludesGraph(r, f) })
	}
}

func cmdMacro(ctx context.Context, c *call) error {
	// macro --expand X は expand X と同じ。使い方の表にも書いてあるので、フラグを
	// 二重に持たずに expand へそのまま渡す（--steps や --use、ビルドの設定も同じに効く）
	if rest, ok := takeExpandFlag(c.pos); ok {
		c.pos = rest
		return cmdExpand(ctx, c)
	}
	prof := c.markProfileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "macro NAME..."); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.Macros(ctx, c.pos)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Macros(r) })
}

// takeExpandFlag は引数から --expand（-expand、--expand=X も）を取り除く。
// --expand=X の X は位置引数として残す。`--` より後ろは位置引数なので見ない。
func takeExpandFlag(args []string) ([]string, bool) {
	for i, a := range args {
		if a == "--" {
			break
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		if !strings.HasPrefix(a, "-") || name != "expand" {
			continue
		}
		rest := append([]string{}, args[:i]...)
		if hasVal {
			rest = append(rest, val)
		}
		return append(rest, args[i+1:]...), true
	}
	return args, false
}

func cmdEnum(ctx context.Context, c *call) error {
	prof := c.markProfileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "enum TYPE|MEMBER"); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.Enum(ctx, c.pos[0])
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Enum(r) })
}

func cmdValue(ctx context.Context, c *call) error {
	prefix := c.fs.String("prefix", "", "only names starting with this (SSL_R_, TLS_ST_)")
	limit := c.fs.Int("limit", 0, "most matches to list (default 100)")
	bits := c.fs.Bool("bits", false, "read the value as flags: the single-bit constants whose bits make it up, and what is left")
	prof := c.markProfileFlags()
	// 負の数（-1）はフラグと読まれるので、先に位置引数へ取り出す
	var neg string
	for i, a := range c.pos {
		if len(a) > 1 && a[0] == '-' && a[1] >= '0' && a[1] <= '9' {
			neg = a
			c.pos = append(append([]string{}, c.pos[:i]...), c.pos[i+1:]...)
			break
		}
	}
	if err := c.parse(); err != nil {
		return err
	}
	if neg != "" {
		c.pos = append([]string{neg}, c.pos...)
	}
	if err := c.need(1, "value N [--prefix P] [--bits]"); err != nil {
		return err
	}
	if _, err := engine.ParseValue(c.pos[0]); err != nil {
		return c.badArg(err.Error())
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.ValuesWith(ctx, engine.ValueOptions{Value: c.pos[0], Prefix: *prefix, Limit: *limit, Bits: *bits})
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Values(r) })
}

func cmdMessage(ctx context.Context, c *call) error {
	o := engine.MessageOptions{}
	c.fs.StringVar(&o.Dir, "dir", "", "only files under this directory")
	c.fs.IntVar(&o.Limit, "limit", 100, "most uses to list")
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "message NAME [--dir D] [--limit N]"); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	o.Name, o.Dir = c.pos[0], c.localPath(o.Dir)
	r, err := e.Message(ctx, o)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Message(r) })
}

func cmdContext(ctx context.Context, c *call) error {
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "context NAME|FILE:LINE"); err != nil {
		return err
	}
	word, file, line := funcTarget(c.pos[0])
	e, err := c.engine()
	if err != nil {
		return err
	}
	if err := c.checkLine(e, c.pos[0]); err != nil {
		return err
	}
	file = c.localPath(file)
	for i, p := range c.pos {
		c.pos[i] = c.localLoc(p, true)
	}
	if len(c.pos) > 1 {
		r, err := e.ContextMany(ctx, c.pos)
		if err != nil {
			return err
		}
		// 上限は関数ごとに割る（後ろから切ると、後の関数がまるごと消える）
		max := *c.maxChars
		if max > 0 {
			max -= utf8.RuneCountInString(c.indexWarning(r)) + 1
		}
		return c.emit(r, func() string { return c.shortenedTo(render.ContextManyFit(r, max), render.ContextMany(r)) })
	}
	r, err := e.Context(ctx, word, file, line)
	if err != nil {
		return err
	}
	// --max-chars は部分ごとに割る（本体から縮め、呼び出し先・呼び出し元を残す）。索引が
	// 古い注意の行の分は先に引いておく
	max := *c.maxChars
	if max > 0 {
		max -= utf8.RuneCountInString(c.indexWarning(r)) + 1
	}
	return c.emit(r, func() string { return c.shortenedTo(render.ContextFit(r, max), render.Context(r)) })
}

func cmdUnused(ctx context.Context, c *call) error {
	c.dirAlias()
	global := c.fs.Bool("global", false, "functions with external linkage that nothing in the whole tree uses (reads the gtags reference index)")
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	scope := ""
	if len(c.pos) > 0 {
		scope = c.pos[0]
	}
	if err := c.scopeFlag(&scope); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	scope = c.localPath(scope)
	r, err := e.UnusedWith(ctx, scope, *global)
	if err != nil {
		return err
	}
	return c.emitList(*format, r, func() string { return render.Unused(r) })
}

func cmdLogsite(ctx context.Context, c *call) error {
	o := engine.LogsiteOptions{}
	c.fs.StringVar(&o.Dir, "dir", "", "only sources under this directory")
	c.fs.IntVar(&o.Limit, "limit", 10, "most places to show (max 50)")
	format := c.locFlag()
	c.choiceVar(&o.Group, "group", "", "count the places per dir, file or func instead of listing them (when many places print the same text)", false, "dir", "file", "func")
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "logsite \"TEXT\" [--dir D] [--limit N] [--group dir|file|func]"); err != nil {
		return err
	}
	// 引用符で包まずに渡された文も、空白でつないで 1 つの文として読む
	o.Text = strings.Join(c.pos, " ")
	e, err := c.engine()
	if err != nil {
		return err
	}
	o.Dir = c.localPath(o.Dir)
	r, err := e.Logsite(ctx, o)
	if err != nil {
		return err
	}
	c.clampNote("limit", min(o.Limit, engine.LogsiteMaxLimit))
	return c.emitList(*format, r, func() string { return render.Logsite(r) })
}

func cmdCycles(ctx context.Context, c *call) error {
	c.dirAlias()
	includes := c.fs.Bool("includes", false, "#include cycles instead of recursion")
	format := c.graphFlag()
	if err := c.parse(); err != nil {
		return err
	}
	scope := ""
	if len(c.pos) > 0 {
		scope = c.pos[0]
	}
	if err := c.scopeFlag(&scope); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	scope = c.localPath(scope)
	var r engine.CyclesResult
	if *includes {
		r, err = e.IncludeCycles(ctx, scope)
	} else {
		r, err = e.Cycles(ctx, scope)
	}
	if err != nil {
		return err
	}
	return c.emitGraph(*format, r, func() string { return render.Cycles(r) }, func(f string) string { return render.CyclesGraph(r, f) })
}

func cmdHubs(ctx context.Context, c *call) error {
	c.dirAlias()
	headers := c.fs.Bool("headers", false, "rank headers by how many source files include them instead of functions")
	top := c.fs.Int("top", 20, "rows per list")
	format := c.locFlag()
	c.fs.IntVar(top, "limit", 20, "same as --top")
	if err := c.parse(); err != nil {
		return err
	}
	scope := ""
	if len(c.pos) > 0 {
		scope = c.pos[0]
	}
	if err := c.scopeFlag(&scope); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	scope = c.localPath(scope)
	if *headers {
		r, err := e.HeaderHubs(ctx, scope, *top)
		if err != nil {
			return err
		}
		return c.emitList(*format, r, func() string { return render.HeaderHubs(r) })
	}
	r, err := e.Hubs(ctx, scope, *top)
	if err != nil {
		return err
	}
	return c.emitList(*format, r, func() string { return render.Hubs(r) })
}

func cmdLocks(ctx context.Context, c *call) error {
	all := c.fs.Bool("all", false, "keep calls to macros (Assert, getters) in the list of calls made with a lock held")
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "locks NAME|FILE:LINE"); err != nil {
		return err
	}
	word, file, line := funcTarget(c.pos[0])
	e, err := c.engine()
	if err != nil {
		return err
	}
	if err := c.checkLine(e, c.pos[0]); err != nil {
		return err
	}
	file = c.localPath(file)
	r, err := e.LocksWith(ctx, engine.LocksOptions{Word: word, File: file, Line: line, All: *all})
	if err != nil {
		return err
	}
	return c.emitList(*format, r, func() string { return render.Locks(r) })
}

// useFlag は --use NAME=FILE[:LINE] を何度でも受ける。
type useFlag map[string]string

func (u useFlag) String() string { return "" }

func (u useFlag) Set(s string) error {
	name, at, ok := strings.Cut(s, "=")
	if !ok || name == "" || at == "" {
		return errors.New("--use takes NAME=FILE or NAME=FILE:LINE")
	}
	u[name] = at
	return nil
}

// expandOpts は expand の表示と展開の範囲のフラグ。
type expandOpts struct {
	steps *bool
	use   useFlag
	depth *int
	keep  listFlag
}

func expandFlags(c *call) *expandOpts {
	o := &expandOpts{use: useFlag{}}
	o.steps = c.fs.Bool("steps", false, "show the text after each macro is expanded")
	c.fs.Var(o.use, "use", "for a macro with several #defines, the one to use: NAME=FILE[:LINE] (repeatable)")
	o.depth = c.fs.Int("depth", 0, "expand only this many levels (1 = only the macros written in the expression); 0 = all")
	c.fs.Var(&o.keep, "keep", "NAME[,NAME...] macros to leave unexpanded (repeatable)")
	return o
}

func cmdExpand(ctx context.Context, c *call) error {
	xo := expandFlags(c)
	prof := c.markProfileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	if err := c.need(1, "expand EXPR|FILE:LINE [--steps] [--use NAME=FILE[:LINE]] [--depth N] [--keep NAME,...]"); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	return runExpand(ctx, c, strings.Join(c.pos, " "), xo)
}

// runExpand は式か FILE:LINE の文を展開する。FILE:LINE は、そのファイルがあるときだけ。
func runExpand(ctx context.Context, c *call, arg string, xo *expandOpts) error {
	e, err := c.engine()
	if err != nil {
		return err
	}
	o := engine.ExpandOptions{Expr: arg, Use: xo.use, Depth: *xo.depth, Keep: xo.keep}
	if f, line, end := splitLoc(arg); line > 0 && end == 0 {
		f = c.localPath(f)
		if fi, err := os.Stat(e.Abs(f)); err == nil && !fi.IsDir() {
			o.Expr, o.File, o.Line = "", f, line
		}
	}
	r, err := e.Expand(ctx, o)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Expand(r, *xo.steps) })
}

func cmdHooks(ctx context.Context, c *call) error {
	c.dirAlias()
	prof := c.markProfileFlags()
	if err := c.parse(); err != nil {
		return err
	}
	scope := ""
	if len(c.pos) > 0 {
		scope = c.pos[0]
	}
	if err := c.scopeFlag(&scope); err != nil {
		return err
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	scope = c.localPath(scope)
	if ctx, err = c.withProfile(ctx, e, prof); err != nil {
		return err
	}
	r, err := e.Hooks(ctx, scope)
	if err != nil {
		return err
	}
	return c.emit(r, func() string { return render.Hooks(r) })
}

// checkLine は FILE:LINE（FILE:A-B）の行が 1 からファイルの行数までにあるかを見る。外なら
// 使い方の誤り（行 0 を名前として探したり、ファイルの後ろを「#if の外」と答えたりしない）。
// ファイルが読めなければ何も言わない（コマンドが自分で言う）。
func (c *call) checkLine(e *engine.Engine, arg string) error {
	if !reLoc.MatchString(arg) {
		return nil
	}
	file, start, end := splitLoc(arg)
	if start < 1 {
		return c.badArg(arg + ": line numbers start at 1")
	}
	ft, err := e.Read(c.localPath(file), 1, 1)
	if err != nil {
		return nil
	}
	if start > ft.Total || end > ft.Total {
		return c.badArg(fmt.Sprintf("%s has %d lines; %s is past the end", file, ft.Total, arg))
	}
	return nil
}
