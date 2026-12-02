package engine

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- raises ----

// 関数から呼び出し先を数段たどって、エラーを出す所・止める所（postgres の
// ereport(ERROR)、Linux の BUG_ON、OpenSSL の ERR_raise、abort など）を集める。
// 「この関数はどんなエラーで抜けうるか」を、呼び出し先の本体を 1 つずつ開かずに
// 見渡すため。呼び出し先のたどり方は callees と同じ（calleeLevel）で、関数の数と
// 時間で打ち切る。見分け方は errSiteRules の表 1 つにまとめ、足しやすくしてある。

// errSiteRule はエラーを出す呼び出しの見分け方の 1 行。
type errSiteRule struct {
	name   *regexp.Regexp // 呼び出しの名前
	family string         // どこの書き方か（postgres、linux、openssl、c）
	level  string         // 重さ。空なら how で引数から読む
	// how は引数から重さを読む方法。"pglevel" は 1 つ目の引数（ERROR、FATAL、変数）、
	// "kern" は printk の KERN_ の印、"exit" は exit の引数（0 なら数えない）
	how string
}

// 重さの名前。render はこの順に並べる（重い順）
const (
	levelPanic    = "PANIC"
	levelBug      = "BUG"
	levelAbort    = "abort"
	levelExit     = "exit"
	levelFatal    = "FATAL"
	levelSSLFatal = "SSL fatal"
	levelError    = "ERROR"
	levelOpenSSL  = "openssl error"
	levelVar      = "level from variable"
	levelWarn     = "WARN"
	levelLogErr   = "logs an error"
	levelAssert   = "assert" // 多くはデバッグのビルドだけで効くので最後
)

// RaiseLevels は重さの並び（重い順）。
var RaiseLevels = []string{levelPanic, levelBug, levelAbort, levelExit, levelFatal, levelSSLFatal, levelError, levelOpenSSL, levelVar, levelWarn, levelLogErr, levelAssert}

var errSiteRules = []errSiteRule{
	{name: regexp.MustCompile(`^(?:elog|ereport|ereport_domain)$`), family: "postgres", how: "pglevel"},
	{name: regexp.MustCompile(`^BUG(?:_ON)?$`), family: "linux", level: levelBug},
	{name: regexp.MustCompile(`^panic$`), family: "linux", level: levelPanic},
	{name: regexp.MustCompile(`^WARN(?:_ON)?(?:_ONCE|_RATELIMIT)?$`), family: "linux", level: levelWarn},
	{name: regexp.MustCompile(`^(?:pr|dev|netdev)_(?:err|crit|alert|emerg)(?:_once|_ratelimited)?$`), family: "linux", level: levelLogErr},
	{name: regexp.MustCompile(`^printk$`), family: "linux", how: "kern"},
	{name: regexp.MustCompile(`^(?:ERR_raise|ERR_raise_data|ERR_put_error)$`), family: "openssl", level: levelOpenSSL},
	// SSLerr、EVPerr、RSAerr（1.1 の書き方。名前の末尾が err の大文字の名前）
	{name: regexp.MustCompile(`^[A-Z][A-Z0-9]*err$`), family: "openssl", level: levelOpenSSL},
	{name: regexp.MustCompile(`^SSLfatal(?:_data|_alert)?$`), family: "openssl", level: levelSSLFatal},
	{name: regexp.MustCompile(`^abort$`), family: "c", level: levelAbort},
	{name: regexp.MustCompile(`^_?_?[eE]xit$`), family: "c", how: "exit"},
	{name: regexp.MustCompile(`^(?:assert|Assert)$`), family: "c", level: levelAssert},
}

// postgres のエラーにならない重さ（ログや注意を出して戻ってくる）
var pgNonError = regexp.MustCompile(`^(?:DEBUG[1-5]|LOG|LOG_SERVER_ONLY|COMMERROR|INFO|NOTICE|WARNING|WARNING_CLIENT_ONLY)$`)

var reKernErr = regexp.MustCompile(`^KERN_(?:ERR|CRIT|ALERT|EMERG)$`)

// RaisesOptions はエラーを出す所を集める条件。
type RaisesOptions struct {
	Word  string
	File  string
	Line  int
	Depth int      // 呼び出し先を何段たどるか（1〜5、0 なら 2）
	Level []string // この重さだけ（大文字小文字は問わない）
}

// RaiseHop は経路の 1 段。Func が Line で次の関数を呼ぶ。
type RaiseHop struct {
	Func string `json:"func"`
	File string `json:"file"`
	Line int    `json:"line"`
	// Through は、次の関数を関数ポインタを通して呼んでいること（"->smgr_readv"）
	Through string `json:"through,omitempty"`
}

// RaiseSite はエラーを出す（止める）1 か所。
type RaiseSite struct {
	Level  string `json:"level"`
	Family string `json:"family"`
	Call   string `json:"call"`
	// LevelFrom は重さが変数（ereport(elevel, ...)）のときの、その式
	LevelFrom string     `json:"level_from,omitempty"`
	Func      string     `json:"func"`
	File      string     `json:"file"`
	Line      int        `json:"line"`
	Text      string     `json:"text"`
	Via       []RaiseHop `json:"via,omitempty"` // 起点の関数からここまで（空なら起点の中）
	When      []string   `json:"when,omitempty"`
	Cond      *Cond      `json:"cond,omitempty"`
}

// RaiseGroup は同じ重さの所の一覧。
type RaiseGroup struct {
	Level string      `json:"level"`
	Sites []RaiseSite `json:"sites"`
}

type RaisesResult struct {
	Func   string       `json:"func"`
	File   string       `json:"file"`
	Line   int          `json:"line"`
	Depth  int          `json:"depth"`
	Groups []RaiseGroup `json:"groups"`
	Total  int          `json:"total"`
	// Funcs は読んだ関数の数、Skipped は上限で読まなかった呼び出し先の数
	Funcs     int    `json:"funcs"`
	Skipped   int    `json:"skipped,omitempty"`
	Truncated string `json:"truncated,omitempty"` // 打ち切った理由（time、functions）
	// PointerCalls は、関数ポインタを通す呼び出しのうち、行き先を読まなかったもの（FILE:LINE ->m）
	PointerCalls []string `json:"pointer_calls,omitempty"`
	Elapsed      string   `json:"elapsed,omitempty"`
	Hint         string   `json:"hint,omitempty"`
	// Filtered は重さを選んで聞かれたこと（文章でも重さごとに切らずに全部を書く）
	Filtered bool `json:"-"`
}

const (
	raisesDefaultDepth = 2
	raisesMaxDepth     = 5
	raisesFanout       = 40 // 1 関数あたりにたどる呼び出し先の上限（path と同じ）
	raisesVisitBudget  = 200
	raisesTimeBudget   = 20 * time.Second
	raisesWorkers      = 6 // 1 つの段の関数を並べて読む数
	// raisesPointerLookups は関数ポインタを通す呼び出しの行き先を引く数の上限（1 回が重い）、
	// raisesPointerFanout は 1 つの呼び出しから読む行き先の数
	raisesPointerLookups = 8
	raisesPointerFanout  = 4
)

// Raises は関数 F と、そこから depth 段までの呼び出し先の中の、エラーを出す所を重さごとに返す。
func (e *Engine) Raises(ctx context.Context, o RaisesOptions) (RaisesResult, error) {
	// 取り込みの閉包の印は、この問い合わせの中では 1 回だけ確かめる（visibility.go）
	ctx = withVisScope(ctx)
	t0 := time.Now()
	file, line := o.File, o.Line
	if file == "" || line < 1 {
		if o.Word == "" {
			return RaisesResult{}, errors.New("pass a function name, or file and line")
		}
		loc, err := e.ResolveFunc(ctx, o.Word)
		if err != nil {
			return RaisesResult{}, err
		}
		file, line = loc.File, loc.Line
	}
	depth := o.Depth
	if depth <= 0 {
		depth = raisesDefaultDepth
	}
	depth = min(depth, raisesMaxDepth)
	abs := e.Abs(file)
	fr, ok := funcRangeAt(abs, line)
	if !ok {
		return RaisesResult{}, errors.New("no function found around " + e.Rel(abs) + ":" + strconv.Itoa(line))
	}
	name := fr.Name
	res := RaisesResult{Func: name, File: e.Rel(abs), Line: fr.Start, Depth: depth, Groups: []RaiseGroup{}}
	want := map[string]bool{}
	for _, l := range o.Level {
		for _, x := range strings.Split(l, ",") {
			if x = strings.TrimSpace(x); x != "" {
				want[strings.ToLower(x)] = true
			}
		}
	}
	res.Filtered = len(want) > 0

	type node struct {
		name, abs string
		line      int
		via       []RaiseHop
		score     int
	}
	// read は 1 つの関数を読んだ結果（並べて読み、読んだ順に関係なく node の順にまとめる）
	type read struct {
		done  bool
		found []RaiseSite
		spans [][2]int
		set   calleeSet
		err   error
	}
	// ptrCall は関数ポインタを通す呼び出し 1 つ。near は起点の関数と共通のディレクトリの深さ
	type ptrCall struct {
		n    node
		rel  string
		ic   IndirectCall
		near int
	}
	var sites []RaiseSite
	seenSite := map[string]bool{}
	visited := map[string]bool{name + "@" + res.File: true}
	level := []node{{name: name, abs: abs, line: fr.Start}}
	opts := CalleesOptions{}
	deadline := t0.Add(raisesTimeBudget)
	lookups := 0 // 関数ポインタの行き先を引いた数
	var unfollowed []string
	sizes := map[string][]search.FuncRange{}
	for d := 0; len(level) > 0; d++ {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		// 読む数の上限の外は読まない（点数の高い順に並べてある）
		if room := raisesVisitBudget - res.Funcs; len(level) > room {
			res.Skipped += len(level) - room
			res.Truncated = "functions"
			level = level[:max(room, 0)]
		}
		reads := make([]read, len(level))
		var wg sync.WaitGroup
		sem := make(chan struct{}, raisesWorkers)
		for i, n := range level {
			wg.Add(1)
			go func(i int, n node) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if ctx.Err() != nil || time.Now().After(deadline) {
					return
				}
				r := read{done: true}
				r.found, r.spans = scanErrSites(n.abs, n.line)
				if d < depth {
					r.set, _, _, r.err = e.calleeLevel(ctx, n.abs, n.line, 0, n.name, opts, nil, false)
				}
				reads[i] = r
			}(i, n)
		}
		wg.Wait()
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		var next []node
		var ptrs []ptrCall
		for i, n := range level {
			r := reads[i]
			if !r.done {
				res.Truncated = "time"
				res.Skipped++
				continue
			}
			res.Funcs++
			for _, s := range r.found {
				key := n.abs + ":" + strconv.Itoa(s.Line)
				if seenSite[key] {
					continue
				}
				seenSite[key] = true
				s.Func, s.File, s.Via = n.name, e.Rel(n.abs), n.via
				sites = append(sites, s)
			}
			if d >= depth || r.err != nil {
				continue
			}
			rel := e.Rel(n.abs)
			// 呼び出し先は、読みに行く価値の高い順に（ログの文を組み立てる関数は読まない）
			cands := append([]Callee(nil), r.set.direct...)
			scores := make(map[string]int, len(cands))
			for _, c := range cands {
				sc, _ := e.calleeInterest(c, rel, sizes)
				scores[c.Name] = sc
			}
			sort.SliceStable(cands, func(i, j int) bool { return scores[cands[i].Name] > scores[cands[j].Name] })
			taken := 0
			for _, c := range cands {
				if !c.Follow || c.Def == nil || c.Kind != "func" || inSpans(r.spans, c.CallLine) || errSiteRuleFor(c.Name) != nil || c.ViaMacro != "" && errSiteRuleFor(c.ViaMacro) != nil || reNoiseCall.MatchString(c.Name) {
					continue // エラーを出す仕組みそのもの（errstart、ERR_new）は中まで読まない
				}
				key := c.Name + "@" + c.Def.File
				if visited[key] {
					continue
				}
				if taken == raisesFanout {
					res.Skipped++
					res.Truncated = "fan-out"
					continue
				}
				visited[key] = true
				taken++
				via := append(append([]RaiseHop(nil), n.via...), RaiseHop{Func: n.name, File: rel, Line: c.CallLine})
				next = append(next, node{name: c.Name, abs: e.Abs(c.Def.File), line: c.Def.Line, via: via, score: scores[c.Name]})
			}
			for _, ic := range r.set.indirect {
				ptrs = append(ptrs, ptrCall{n: n, rel: rel, ic: ic, near: sharedDirDepth(rel, res.File)})
			}
		}
		// 関数ポインタを通す呼び出しの行き先も読む（callees と同じ引き方）。1 回が重いので、
		// 起点の関数に近いディレクトリの呼び出しから数を限って引く（メモリやハッシュの表の
		// ような汎用の部品の ->alloc より、同じ部分の ->smgr_readv）
		sort.SliceStable(ptrs, func(i, j int) bool { return ptrs[i].near > ptrs[j].near })
		k := min(len(ptrs), max(raisesPointerLookups-lookups, 0))
		if time.Now().After(deadline) {
			k = 0
		}
		lookups += k
		targets := make([][]string, k)
		var pw sync.WaitGroup
		for i := 0; i < k; i++ {
			pw.Add(1)
			go func(i int) {
				defer pw.Done()
				targets[i], _ = e.raisesPointerTargets(ctx, ptrs[i].rel, ptrs[i].ic)
			}(i)
		}
		pw.Wait()
		for i, p := range ptrs {
			label := ptrLabel(p.ic)
			at := p.rel + ":" + strconv.Itoa(p.ic.CallLine) + " " + label
			if i >= k {
				unfollowed = append(unfollowed, at)
				continue
			}
			if len(targets[i]) == 0 {
				unfollowed = append(unfollowed, at+" (no target found)")
				continue
			}
			for j, t := range targets[i] {
				if j == raisesPointerFanout {
					unfollowed = append(unfollowed, at+" ("+strconv.Itoa(len(targets[i])-j)+" more target(s))")
					break
				}
				l := e.linkageOf(ctx, t)
				if len(l.defs) == 0 {
					continue
				}
				def := l.defs[0]
				key := t + "@" + def.File
				if visited[key] {
					continue
				}
				visited[key] = true
				via := append(append([]RaiseHop(nil), p.n.via...), RaiseHop{Func: p.n.name, File: p.rel, Line: p.ic.CallLine, Through: label})
				// 関数ポインタの行き先は、それぞれが本当の処理（mdreadv）のことが多い
				next = append(next, node{name: t, abs: e.Abs(def.File), line: def.Line, via: via, score: 20})
			}
		}
		// 次の段は点数の高い順に読む（時間で切れても、読む価値の高い関数を先に読んでいる）
		sort.SliceStable(next, func(i, j int) bool { return next[i].score > next[j].score })
		level = next
	}
	res.PointerCalls = unfollowed

	// 実行の条件（[when]）と #if を付ける
	var g guardCache
	locs := make([]Loc, len(sites))
	for i := range sites {
		sites[i].When = g.atWord(e.Abs(sites[i].File), sites[i].Line, sites[i].Call)
		locs[i] = Loc{File: sites[i].File, Line: sites[i].Line}
	}
	for i, c := range e.condNotes(ctx, locs) {
		sites[i].Cond = c
	}
	byLevel := map[string][]RaiseSite{}
	// 重さが変数の所（ereport(elevel, ...)）は、ERROR のような重さを聞かれたときも残す。
	// 呼ぶ側が ERROR を渡すかもしれない（読み出しの失敗の報告 md_readv_report がそう）
	keepVar := want[strings.ToLower(levelError)] || want[strings.ToLower(levelFatal)] || want[strings.ToLower(levelPanic)]
	keptVar := 0
	for _, s := range sites {
		if len(want) > 0 && !want[strings.ToLower(s.Level)] {
			if !(keepVar && s.Level == levelVar) {
				continue
			}
			keptVar++
		}
		byLevel[s.Level] = append(byLevel[s.Level], s)
		res.Total++
	}
	for _, l := range RaiseLevels {
		if ss := byLevel[l]; len(ss) > 0 {
			// 本物のエラー（読めない、足りない）を先に、switch の default の「知らない値」と
			// プロセスを終える所は後に。その中で起点に近い順、同じ深さなら場所の順
			sort.SliceStable(ss, func(i, j int) bool {
				if ri, rj := routineSite(ss[i]), routineSite(ss[j]); ri != rj {
					return !ri
				}
				if len(ss[i].Via) != len(ss[j].Via) {
					return len(ss[i].Via) < len(ss[j].Via)
				}
				if ss[i].File != ss[j].File {
					return ss[i].File < ss[j].File
				}
				return ss[i].Line < ss[j].Line
			})
			res.Groups = append(res.Groups, RaiseGroup{Level: l, Sites: ss})
		}
	}
	res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
	switch {
	case res.Truncated != "":
		res.Hint = "stopped early (" + res.Truncated + "); " + strconv.Itoa(res.Skipped) + " callee(s) not read (the more likely ones were read first): lower --depth, or ask raises on one of the callees"
	case res.Total == 0 && len(want) > 0 && len(sites) > 0:
		res.Hint = "error sites were found, but none at the level asked for; drop --level to see them"
	case res.Total == 0:
		res.Hint = "no error site seen; error macros not in the table are not followed"
	}
	if keptVar > 0 {
		res.Hint = joinNote(res.Hint, strconv.Itoa(keptVar)+" site(s) whose level comes from a variable are kept: the caller may pass the level asked for")
	}
	if n := len(res.PointerCalls); n > 0 {
		shown := res.PointerCalls
		if len(shown) > 3 {
			shown = shown[:3]
		}
		h := strconv.Itoa(n) + " call(s) through function pointers not followed (" + strings.Join(shown, ", ")
		if n > len(shown) {
			h += ", ..."
		}
		res.Hint = joinNote(res.Hint, h+"); run `targets FILE:LINE` and raises on a target")
	}
	if depth <= raisesDefaultDepth && res.Truncated == "" {
		res.Hint = joinNote(res.Hint, strconv.Itoa(depth)+" callee level(s) read; --depth 4 reads deeper")
	}
	return res, nil
}

// reRoutineMsg は、本物のエラーではなく「あり得ない値」を言うだけの決まり文句の頭。
var reRoutineMsg = regexp.MustCompile(`(?i)"\s*(?:unrecognized|unexpected|unknown|invalid)\b`)

// routineSite は、読む価値の低いエラーの所か: switch の default で知らない値を言うもの
// （`elog(ERROR, "unrecognized ...")`）と、プロセスを終える所（exit、proc_exit の中）。
func routineSite(s RaiseSite) bool {
	if reRoutineMsg.MatchString(s.Text) {
		return true
	}
	for _, w := range s.When {
		if strings.Contains(w, "default") {
			return true
		}
	}
	return s.Level == levelExit
}

// sharedDirDepth は 2 つのファイル（root からの相対）の、共通のディレクトリの段の数。
func sharedDirDepth(a, b string) int {
	pa, pb := strings.Split(a, "/"), strings.Split(b, "/")
	n := 0
	for n < len(pa)-1 && n < len(pb)-1 && pa[n] == pb[n] {
		n++
	}
	return n
}

// raisesPointerTargets は関数ポインタを通す呼び出し ic の行き先の関数の名前。
func (e *Engine) raisesPointerTargets(ctx context.Context, rel string, ic IndirectCall) ([]string, error) {
	if ic.Pointer {
		return e.indirectTargetNames(ctx, rel, &ic)
	}
	t, err := e.Targets(ctx, TargetsOptions{File: rel, Line: ic.CallLine, Member: ic.Name, noDefs: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, x := range t.Targets {
		out = append(out, x.Func)
	}
	return out, nil
}

func errSiteRuleFor(name string) *errSiteRule {
	for i := range errSiteRules {
		if errSiteRules[i].name.MatchString(name) {
			return &errSiteRules[i]
		}
	}
	return nil
}

func inSpans(spans [][2]int, line int) bool {
	for _, s := range spans {
		if s[0] <= line && line <= s[1] {
			return true
		}
	}
	return false
}

// funcRangeAt は line 行を囲む関数の範囲（入れ子なら内側）。
func funcRangeAt(absFile string, line int) (search.FuncRange, bool) {
	var out search.FuncRange
	ok := false
	for _, fr := range search.CachedFunctionRanges(absFile) {
		if !fr.Table && fr.Start <= line && line <= fr.End {
			out, ok = fr, true
		}
	}
	return out, ok
}

// tokCache はファイルを字句に分けたもの。1 つのファイルの関数をいくつも読むので使い回す。
var tokCache = struct {
	sync.Mutex
	m map[string]tokEntry
}{m: map[string]tokEntry{}}

type tokEntry struct {
	first *string // 読んだときの行の配列（ファイルが変わると作り直される）
	toks  []search.CTok
}

func fileTokens(absFile string) []search.CTok {
	lines, err := search.CachedLines(absFile)
	if err != nil {
		return nil
	}
	tokCache.Lock()
	defer tokCache.Unlock()
	if len(lines) == 0 {
		return nil
	}
	if t, ok := tokCache.m[absFile]; ok && t.first == &lines[0] {
		return t.toks
	}
	if len(tokCache.m) > 256 {
		tokCache.m = map[string]tokEntry{}
	}
	t := search.TokenizeC(lines)
	tokCache.m[absFile] = tokEntry{first: &lines[0], toks: t}
	return t
}

// funcTokens は line 行から始まる関数の本体の字句（# の行は除く）と、その範囲を返す。
func funcTokens(absFile string, line int) ([]search.CTok, search.FuncRange, bool) {
	fr, ok := funcRangeAt(absFile, line)
	if !ok {
		return nil, fr, false
	}
	all := fileTokens(absFile)
	lo := sort.Search(len(all), func(i int) bool { return all[i].Line >= fr.Start })
	hi := sort.Search(len(all), func(i int) bool { return all[i].Line > fr.End })
	var out []search.CTok
	inDirective := false
	for _, t := range all[lo:hi] {
		switch t.Kind {
		case 'P':
			inDirective = true
			continue
		case 'E':
			inDirective = false
			continue
		}
		if !inDirective {
			out = append(out, t)
		}
	}
	return out, fr, true
}

// closeParen は toks[open] の ( と対になる ) の位置。無ければ len(toks)-1。
func closeParen(toks []search.CTok, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		if isPunct(toks[i], "(") {
			depth++
		} else if isPunct(toks[i], ")") {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(toks) - 1
}

// firstArg は toks[open] の ( から始まる引数の 1 つ目の字句。
func firstArg(toks []search.CTok, open, close int) []search.CTok {
	depth := 0
	for i := open + 1; i < close; i++ {
		switch {
		case isPunct(toks[i], "("), isPunct(toks[i], "["), isPunct(toks[i], "{"):
			depth++
		case isPunct(toks[i], ")"), isPunct(toks[i], "]"), isPunct(toks[i], "}"):
			depth--
		case isPunct(toks[i], ",") && depth == 0:
			return toks[open+1 : i]
		}
	}
	return toks[open+1 : close]
}

func tokText(ts []search.CTok) string {
	var b strings.Builder
	for i, t := range ts {
		if i > 0 && t.Kind != 'p' && ts[i-1].Kind != 'p' {
			b.WriteByte(' ')
		}
		if t.Kind == 's' {
			b.WriteString(`"` + t.Text + `"`)
		} else {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// isMemberTok は toks[i] の名前が . や -> の後ろ（メンバー）か。
func isMemberTok(toks []search.CTok, i int) bool {
	return i > 0 && (isPunct(toks[i-1], ".") || isPunct(toks[i-1], ">") && i > 1 && isPunct(toks[i-2], "-"))
}

// scanErrSites は line 行から始まる関数の本体の、エラーを出す呼び出しを返す。spans は
// その呼び出しの行の範囲（中の errmsg や errstart の呼び出しは、たどる先から外す）。
func scanErrSites(absFile string, line int) ([]RaiseSite, [][2]int) {
	toks, _, ok := funcTokens(absFile, line)
	if !ok {
		return nil, nil
	}
	lines, _ := search.CachedLines(absFile)
	var out []RaiseSite
	var spans [][2]int
	for i := 0; i+1 < len(toks); i++ {
		t := toks[i]
		if t.Kind != 'i' || !isPunct(toks[i+1], "(") || isMemberTok(toks, i) {
			continue
		}
		r := errSiteRuleFor(t.Text)
		if r == nil {
			continue
		}
		cl := closeParen(toks, i+1)
		arg := firstArg(toks, i+1, cl)
		s := RaiseSite{Level: r.level, Family: r.family, Call: t.Text, Line: t.Line}
		switch r.how {
		case "pglevel":
			a := tokText(arg)
			switch {
			case a == "ERROR" || a == "FATAL" || a == "PANIC":
				s.Level = a
			case pgNonError.MatchString(a) || a == "":
				continue // ログを出して戻ってくる
			default:
				s.Level, s.LevelFrom = levelVar, a
			}
		case "kern":
			s.Level = ""
			for _, x := range arg {
				if x.Kind == 'i' && reKernErr.MatchString(x.Text) {
					s.Level = levelLogErr
				}
			}
			if s.Level == "" {
				continue
			}
		case "exit":
			if a := tokText(arg); a == "0" || a == "EXIT_SUCCESS" {
				continue // 正常の終わり
			}
			s.Level = levelExit
		}
		end := t.Line
		if cl < len(toks) {
			end = toks[cl].Line
		}
		spans = append(spans, [2]int{t.Line, end})
		if t.Line >= 1 && end <= len(lines) {
			s.Text = clipText(collapseSpace(strings.Join(lines[t.Line-1:end], " ")), 140)
		}
		out = append(out, s)
		i = cl // 中の呼び出し（ereport の中の errmsg）は別に数えない
	}
	return out, spans
}
