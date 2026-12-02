package engine

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 貼られたログの 1 行（やエラーの文）から、それを出すソースの行を引く。
//
// ログでは、ソースの書式の %s や %d の所に値が入っている。ソースの側は文字列が
// "could not open file " "\"%s\": %m" のように分けて書かれ、エスケープを含む。
// そこで、ログの文を値らしい所（数、16 進、パス、引用符の中）で切って、残った
// 長めの断片を rg でそのまま（固定の文字列として）探し、当たった行の文の文字列を
// 中身に戻してつなぎ、書式の文字の並びがログの文に順に入っているかを確かめる。
// 点数は、書式の文字のうちログに順に見つかった文字の数。

// LogsiteOptions はログの文からソースの行を引く条件。
type LogsiteOptions struct {
	Text  string
	Dir   string
	Limit int
	// Group は場所を並べる代わりに、dir、file、func ごとに数える（同じ文を出す所が多いとき）
	Group string
}

// LogsiteResult はログの文を出しうるソースの行の一覧（点数の高い順）。
type LogsiteResult struct {
	Text   string   `json:"text"`
	Format bool     `json:"format,omitempty"` // 書式（%s を含む文）として読んだ
	Pieces []string `json:"pieces"`           // rg で探した断片
	Hits   []LogHit `json:"hits"`
	More   int      `json:"more,omitempty"` // 上限で切った残りの数
	Ties   int      `json:"ties,omitempty"` // 一番の点数と同じ点数の hit の数（2 つ以上のとき）
	Hint   string   `json:"hint,omitempty"`
	Files  int      `json:"files,omitempty"` // 読んだファイルの数
	Stmts  int      `json:"statements,omitempty"`
	// Group と Groups は --group のとき。Groups は一番の点数の場所が多いまとまりから
	Group  string     `json:"group,omitempty"`
	Groups []LogGroup `json:"groups,omitempty"`
	// TextLevel はログの文の頭に出ていた重さ（"ERROR:" の ERROR）。違う重さで出す所は下げる
	TextLevel string `json:"text_level,omitempty"`
}

// LogGroup は --group で数えた 1 つのまとまり（ディレクトリ、ファイル、関数）。
type LogGroup struct {
	Key string `json:"key"`
	// Count はまとまりの中の場所の数、Best はそのうち一番の点数（全体で）の場所の数
	Count int `json:"count"`
	Best  int `json:"best"`
	// File と Line はまとまりの中で一番よい場所
	File string `json:"file"`
	Line int    `json:"line"`
	Func string `json:"func,omitempty"`
}

// LogHit はログの文を出しうる 1 か所。
type LogHit struct {
	File   string `json:"file"`
	Line   int    `json:"line"` // 書式の文字列が始まる行
	Func   string `json:"func,omitempty"`
	FuncAt int    `json:"func_line,omitempty"`
	Table  string `json:"table,omitempty"` // 関数の外の表（メッセージの表の項目）
	Call   string `json:"call,omitempty"`  // 文のいちばん外の呼び出し（ereport、printk）
	Inner  string `json:"inner,omitempty"` // 書式を直接受け取る呼び出し（errmsg）
	Level  string `json:"level,omitempty"` // 見えていればログの重さ（ERROR、KERN_ERR、err）
	Format string `json:"format"`          // 文字列をつないで中身に戻した書式
	// Matched は書式の文字のうちログの文に順に見つかった数、Literal は書式の文字の数
	Matched int  `json:"matched"`
	Literal int  `json:"literal"`
	Full    bool `json:"full,omitempty"` // 書式の文字がすべて、値の形も合って並んだ
	// Score は並べる順の点数。Matched に、前置きを出す側（Inside）の Matched と、ログの文に
	// 出ている重さの語（"ERROR:  could not ..." の ERROR）の長さを足したもの
	Score int `json:"score"`
	// Inside は、この行の文がそこの %s / %pV に入って出る、前置きを出す側の行
	Inside *Loc     `json:"inside,omitempty"`
	When   []string `json:"when,omitempty"`
	Cond   *Cond    `json:"cond,omitempty"`
	// Key は表の項目の名前（SSL_R_WRONG_VERSION_NUMBER）。コードはこの名前で出す
	Key    string     `json:"key,omitempty"`
	Raised []LogRaise `json:"raised,omitempty"` // Key を使う所
	// RaisedTotal は Key を使う所の数（Raised は先頭だけ）
	RaisedTotal int `json:"raised_total,omitempty"`
}

// LogRaise は表の項目の名前を使う所（エラーを出す所）。
type LogRaise struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Func string `json:"func,omitempty"`
	Text string `json:"text"`
}

const (
	logsiteDefaultLimit = 10
	logsiteMaxLimit     = 50
	logsiteMaxPieces    = 3
	logsiteMaxPerFile   = 200
	logsiteMaxStmts     = 3000
	logsiteMaxOccur     = 16
	logsiteRaisedShown  = 6
)

var logsiteGlob = "*.c,*.h,*.cc,*.cpp,*.cxx,*.hpp,*.hh,*.hxx,*.y,*.l,*.inc"

// logValue はログの文の中の値らしい所。引用符の中、パス、16 進、数字を含む語
// （sda1、ssl3_get_record のような %s の名前も多くはここに入る）
var logValue = regexp.MustCompile(`"[^"]*"|'[^']*'|(?:[\w.~-]*/){2,}[\w.~-]*|/[\w.~-]+(?:/[\w.~-]*)*|\b0[xX][0-9a-fA-F]+\b|\b\w*\d\w*\b`)

// logSep は断片を切る所。: はログの前置きと本文の区切りによく使われ（"SSL routines:"
// の : は表の文字列には無い）、引用符は値の両側に付く（ソースの側では \" と書かれるので、
// 断片に含めると探せない）。
var logSep = regexp.MustCompile(`["':]`)

// reFmtCut は書式として貼られた文の値の置き場（%s、%lu、%m）。
// カーネルの %pV %pI4 %pad も 1 つの置き場として切る（印の文字を断片に残さない）。
var reFmtCut = regexp.MustCompile(`%[-+ #0']*(?:\d+|\*)?(?:\.(?:\d+|\*)?)?(?:hh|h|ll|l|L|q|j|z|Z|t)?(?:p[A-Z]\w*|p[abdeghimrstx][A-Za-z0-9]{0,3}|[A-Za-z%])`)

var logPunct = regexp.MustCompile(`[.,;()\[\]{}=/]`)

// Logsite はログの文（または書式）を出しうるソースの行を、点数の高い順に返す。
func (e *Engine) Logsite(ctx context.Context, o LogsiteOptions) (LogsiteResult, error) {
	res := LogsiteResult{Text: o.Text, Hits: []LogHit{}, Pieces: []string{}}
	if strings.TrimSpace(o.Text) == "" {
		return res, errors.New("text is required: paste the log line or error message")
	}
	switch o.Group {
	case "", "dir", "file", "func":
	default:
		return res, errors.New("group must be dir, file or func")
	}
	res.Group = o.Group
	dir, err := e.Dir(o.Dir)
	if err != nil {
		res.Hint = err.Error()
		return res, nil
	}
	limit := o.Limit
	if limit <= 0 {
		limit = logsiteDefaultLimit
	} else if limit > logsiteMaxLimit {
		limit = logsiteMaxLimit
	}
	text, isFormat := logText(o.Text)
	res.Format = isFormat
	files := map[string][]search.CTok{}
	seen := map[string]bool{}
	searched := map[string]bool{}
	var cands []logCand
	var dropped []Loc
	// 長い断片から探し、全部の合う書式が無ければ、短い断片まで広げて探し直す
	// （"r/w with ordered data mode" の with 以降は %s に入った値で、ソースには無い）
	for pass := 0; pass < 4; pass++ {
		var pieces []string
		for _, p := range logPieces(text, isFormat, pass) {
			if !searched[p] {
				searched[p] = true
				pieces = append(pieces, p)
			}
		}
		if len(pieces) == 0 {
			continue
		}
		res.Pieces = append(res.Pieces, pieces...)
		found, err := e.logCandidates(ctx, dir, text, isFormat, pieces, files, seen, &dropped)
		if err != nil {
			return res, err
		}
		cands = append(cands, found...)
		full := false
		for _, c := range cands {
			full = full || c.match.full || c.match.whole
		}
		if full || len(cands) >= logsiteMaxStmts {
			break
		}
	}
	if len(res.Pieces) == 0 {
		res.Hint = "the text has no run of plain words to search for (only values); paste more of the message"
		return res, nil
	}
	res.Files = len(files)
	res.Stmts = len(cands)
	if len(cands) == 0 && len(dropped) > 0 {
		var at []string
		for i, l := range dropped {
			if i == 3 {
				at = append(at, fmt.Sprintf("+%d more", len(dropped)-i))
				break
			}
			at = append(at, fmt.Sprintf("%s:%d", e.Rel(l.File), l.Line))
		}
		res.Hint = "string literals contain " + quoteList(res.Pieces) + " (" + strings.Join(at, ", ") + "), but too little of the text matched their format to rank them; read those lines, or paste more of the message"
		return res, nil
	}
	if len(cands) == 0 {
		res.Hint = "no string literal in the C sources contains " + quoteList(res.Pieces) + "; the text may be built at run time, come from a library outside the tree, or be translated (search a shorter part of it)"
		return res, nil
	}
	nestInside(cands)
	tl, tlWord := textLevel(text)
	res.TextLevel = tlWord
	for i := range cands {
		cands[i].score += levelBonus(text, cands[i].st.level, cands[i].match.span)
		// ログの文の頭の重さ（"ERROR:"）と違う重さで出す所（FATAL で終わる道具の pg_fatal、
		// WARNING の elog）は、その文を出せない。重さの語を合わなかった文字として数える
		if cl := canonLevel(cands[i].st.level); tl != "" && cl != "" && cl != tl {
			cands[i].score -= len(tlWord)
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return betterCand(&cands[i], &cands[j], true) })
	for _, c := range cands[1:] {
		if c.score == cands[0].score {
			res.Ties++
		}
	}
	if res.Ties > 0 {
		res.Ties++
	}
	if o.Group != "" {
		e.logGroups(&res, cands, o.Group, limit)
		return res, nil
	}
	if len(cands) > limit {
		res.More = len(cands) - limit
		cands = cands[:limit]
	}
	var locs []Loc
	var g guardCache
	for _, c := range cands {
		h := e.logHit(c)
		// 実行の条件は文の始まりで見る（書式の行は呼び出しの途中のことがある）
		h.When = g.at(c.file, c.st.stmtLine)
		res.Hits = append(res.Hits, h)
		locs = append(locs, Loc{File: h.File, Line: c.st.stmtLine})
	}
	for i, cn := range e.condNotes(ctx, locs) {
		res.Hits[i].Cond = cn
	}
	for i := range res.Hits {
		if res.Hits[i].Key != "" {
			e.logRaised(ctx, &res.Hits[i], text)
		}
	}
	switch {
	case res.Ties > limit:
		res.Hint = fmt.Sprintf("%d places print the same text equally well; count them per directory with --group dir (or file, func), narrow with --dir, or paste the lines logged with it (detail, context) and search those", res.Ties)
	case !res.Hits[0].Full && res.Hits[0].Inside == nil && !cands[0].match.whole:
		res.Hint = "no format matched all of its text in order; the best ones are partial (the message may be built in pieces, or come from a different version of the code)"
	}
	return res, nil
}

// logCandidates は断片を rg で探し、当たった行の文字列を含む書式を読んで、ログの文と突き合わせる。
// 断片を含む文字列のうち、書式とほとんど合わずに落とした所は dropped に足す。
// files（字句に分けたファイル）と seen（読んだ書式）は、探し直しのあいだで使い回す。
func (e *Engine) logCandidates(ctx context.Context, dir, text string, isFormat bool, pieces []string, files map[string][]search.CTok, seen map[string]bool, dropped *[]Loc) ([]logCand, error) {
	var alts []string
	esc := make([]string, len(pieces))
	for i, p := range pieces {
		// ソースの中では \ は \\ と書かれる
		esc[i] = strings.ReplaceAll(p, `\`, `\\`)
		alts = append(alts, regexp.QuoteMeta(esc[i]))
	}
	ms, err := search.Search(ctx, search.Options{
		Pattern: strings.Join(alts, "|"), Dir: dir, Regex: true, CaseSensitive: true,
		FileGlob: logsiteGlob, ContextLines: -1, MaxPerFile: logsiteMaxPerFile,
	})
	if err != nil {
		return nil, err
	}
	var cands []logCand
	for _, m := range ms {
		if len(cands)+len(seen) >= logsiteMaxStmts {
			break
		}
		// 断片が文字列の中にありうる行だけを読む（前に " が無い行は、コメントかコード）。
		// 短い断片（"distance"）はコメントやコードにも大量に当たり、そのファイルを
		// 全部字句に分けると数百ファイルを読むことになる
		if !pieceAfterQuote(m.Text, esc) {
			continue
		}
		toks, ok := files[m.File]
		if !ok {
			lines, err := search.CachedLines(m.File)
			if err == nil {
				toks = search.TokenizeC(lines)
			}
			files[m.File] = toks
		}
		// その行の文字列のうち、断片を含むもの（コメントの中の同じ文は字句に残らない）
		k := sort.Search(len(toks), func(i int) bool { return toks[i].Line >= m.Line })
		for ; k < len(toks) && toks[k].Line == m.Line; k++ {
			if toks[k].Kind != 's' || !containsAny(toks[k].Text, esc) {
				continue
			}
			st := logStatement(toks, k)
			id := m.File + "\x00" + fmt.Sprint(st.groupStart)
			if seen[id] {
				continue
			}
			seen[id] = true
			c := logCand{file: m.File, st: st}
			c.match = matchFormat(text, st.parts, isFormat)
			if c.match.matched < 4 && c.match.matched < st.literal {
				// 文字列は断片を含むが、書式とはほとんど合わない。「どの文字列にも無い」とは
				// 言えないので、場所を残しておく
				*dropped = append(*dropped, Loc{File: m.File, Line: m.Line})
				continue
			}
			cands = append(cands, c)
		}
	}
	return cands, nil
}

// pieceAfterQuote は line の中に、前に " がある所で断片のどれかが出るか。
// 行の頭から始まる文字列の続き（\ で行をまたぐ文字列）は数えない（まれ）。
func pieceAfterQuote(line string, pieces []string) bool {
	q := strings.IndexByte(line, '"')
	if q < 0 {
		return false
	}
	return containsAny(line[q+1:], pieces)
}

func containsAny(s string, subs []string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

func quoteList(xs []string) string {
	var q []string
	for _, x := range xs {
		q = append(q, fmt.Sprintf("%q", x))
	}
	return strings.Join(q, ", ")
}

// logText は貼られた文を比べる形にする。書式（%s を含む）なら、両端の引用符と
// エスケープを戻す。空白の並びは 1 つにまとめる（ソースの側も同じにする）。
func logText(s string) (string, bool) {
	s = strings.TrimSpace(s)
	isFormat := search.HasPrintfSpec(s)
	if isFormat {
		if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
			s = s[1 : len(s)-1]
		}
		if strings.Contains(s, `\"`) || strings.Contains(s, `\n`) || strings.Contains(s, `\t`) || strings.Contains(s, `\\`) {
			s = search.DecodeCString(s)
		}
	}
	return collapseSpace(s), isFormat
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// logPieces は rg で探す断片を選ぶ。値と区切りで切った残りのうち、長いものから
// 3 つまで（一番長いものの半分より短いものは、当たりが多すぎるので探さない）。
// pass 1 からは短い断片も（6 つまで）、pass 2 では . , ( ) / = でも切る。
// pass 3 では、語の並びの頭と尻を断片にする（%s に入った値が数字を含まない
// ただの語のとき: "CMA area reserved could not be activated" の reserved）。
func logPieces(text string, isFormat bool, pass int) []string {
	var cut [][]int
	if isFormat {
		cut = reFmtCut.FindAllStringIndex(text, -1)
	} else {
		for _, m := range logValue.FindAllStringIndex(text, -1) {
			// I/O の /O はパスではない（語の途中から始まる）
			if text[m[0]] == '/' && m[0] > 0 && isIdentByte(text[m[0]-1]) {
				continue
			}
			cut = append(cut, m)
		}
	}
	var runs []string
	last := 0
	for _, m := range cut {
		if m[0] >= last {
			runs = append(runs, text[last:m[0]])
			last = m[1]
		}
	}
	runs = append(runs, text[last:])
	var frags []string
	if pass == 3 {
		return wordRunPieces(runs)
	}
	for _, r := range runs {
		for _, f := range logSep.Split(r, -1) {
			sub := []string{f}
			if pass >= 2 {
				sub = logPunct.Split(f, -1)
			}
			for _, f := range sub {
				f = strings.TrimSpace(f)
				if len(f) < 4 || letters(f) < 3 {
					continue
				}
				frags = append(frags, f)
			}
		}
	}
	sort.SliceStable(frags, func(i, j int) bool { return len(frags[i]) > len(frags[j]) })
	var out []string
	seen := map[string]bool{}
	for _, f := range frags {
		if pass == 0 && (len(out) == logsiteMaxPieces || len(f)*2 < len(frags[0])) || len(out) == 2*logsiteMaxPieces {
			break
		}
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// logsiteMaxWordPieces は pass 3 で探す断片の数の上限。rg は断片をまとめて 1 回で探すので、
// 数より、短い断片が当てる行の数のほうが効く（その行は文字列の中かを確かめてから読む）
const logsiteMaxWordPieces = 16

// wordRunPieces は区切りで切った各並びの、語の頭の並びと尻の並び（2 語以上、12 文字以上）を、
// 長いものから返す。値がただの語（%s）のとき、その語の前と後ろのどちらかがソースの文字列に
// そのまま出ている。
func wordRunPieces(runs []string) []string {
	var frags []string
	for _, r := range runs {
		for _, f := range logSep.Split(r, -1) {
			ws := strings.Fields(f)
			for k := 2; k < len(ws); k++ {
				for _, p := range []string{strings.Join(ws[:k], " "), strings.Join(ws[len(ws)-k:], " ")} {
					if len(p) >= 12 && letters(p) >= 8 {
						frags = append(frags, p)
					}
				}
			}
		}
	}
	sort.SliceStable(frags, func(i, j int) bool { return len(frags[i]) > len(frags[j]) })
	var out []string
	seen := map[string]bool{}
	for _, f := range frags {
		if len(out) == logsiteMaxWordPieces {
			break
		}
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// letters は s の文字（英字のほか、かな・漢字など）の数。数字と記号は数えない。
// 英字だけを数えると、日本語のメッセージは断片にならず、探せない。
// reTextLevel は貼られたログの文の重さの印（"ERROR:  ..."、"[12345] FATAL: ..."）。
// 前置き（時刻、プロセス番号）の後ろの、: が続く大文字の語だけを見る。
var reTextLevel = regexp.MustCompile(`(?:^|[\s\]>])(DEBUG[1-5]?|LOG|INFO|NOTICE|WARNING|WARN|ERROR|ERR|FATAL|PANIC|CRITICAL|CRIT|ALERT|EMERG|EMERGENCY):`)

// textLevel はログの文に出ている重さを、揃えた名前（canonLevel）と書かれた語で返す。
func textLevel(text string) (canon, word string) {
	m := reTextLevel.FindStringSubmatch(text)
	if m == nil {
		return "", ""
	}
	return canonLevel(m[1]), m[1]
}

// canonLevel は重さの名前を揃える（KERN_ERR、LOG_ERR、err、ERROR は同じ error）。
// 分からない名前は ""（比べない）。
func canonLevel(level string) string {
	w := strings.ToLower(level)
	w = strings.TrimPrefix(strings.TrimPrefix(w, "kern_"), "log_")
	switch {
	case w == "err" || w == "error":
		return "error"
	case w == "warn" || w == "warning" || w == "warning_client_only":
		return "warning"
	case w == "crit" || w == "critical":
		return "critical"
	case w == "emerg" || w == "emergency":
		return "emergency"
	case w == "dbg" || strings.HasPrefix(w, "debug"):
		return "debug"
	case w == "log" || w == "log_server_only" || w == "commerror":
		return "log"
	case w == "info", w == "notice", w == "fatal", w == "panic", w == "alert":
		return w
	}
	return ""
}

// logGroups は場所を dir、file、func ごとに数えて res.Groups に入れる（limit まで、残りは More）。
// cands は点数の高い順。まとまりは一番の点数の場所が多い順、同じなら場所の多い順。
func (e *Engine) logGroups(res *LogsiteResult, cands []logCand, by string, limit int) {
	groups := map[string]*LogGroup{}
	var order []string
	for i := range cands {
		c := &cands[i]
		rel := e.Rel(c.file)
		key := rel
		switch by {
		case "dir":
			key = path.Dir(rel) + "/"
			if key == "./" {
				key = "/"
			}
		case "func":
			fn := ""
			if fr, ok := funcRangeAt(c.file, c.st.line); ok {
				fn = fr.Name
			}
			if fn == "" {
				key = "(file scope) " + rel
			} else {
				key = fn + " (" + rel + ")"
			}
		}
		g, ok := groups[key]
		if !ok {
			g = &LogGroup{Key: key, File: rel, Line: c.st.line}
			if fr, ok := funcRangeAt(c.file, c.st.line); ok {
				g.Func = fr.Name
			}
			groups[key] = g
			order = append(order, key)
		}
		g.Count++
		if c.score == cands[0].score {
			g.Best++
		}
	}
	for _, k := range order {
		res.Groups = append(res.Groups, *groups[k])
	}
	sort.SliceStable(res.Groups, func(i, j int) bool {
		a, b := res.Groups[i], res.Groups[j]
		if a.Best != b.Best {
			return a.Best > b.Best
		}
		return a.Count > b.Count
	})
	if len(res.Groups) > limit {
		res.More = len(res.Groups) - limit
		res.Groups = res.Groups[:limit]
	}
	res.Stmts = len(cands)
}

func letters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// logStmt は書式の文字列を含む文。
type logStmt struct {
	groupStart int // 書式の最初の字句の位置
	stmtLine   int // 文の始まりの行
	line       int // その行
	parts      []search.FmtPart
	literal    int    // 書式の文字の数
	specs      int    // 値の置き場の数
	format     string // 表示用
	calls      []string
	level      string
	key        string
}

type logCand struct {
	file  string
	st    logStmt
	match fmtMatch
	score int
	// inside は前置きを出す側の位置（並べ替えで候補の場所が動くので、指す先ではなく値で持つ）
	insideFile string
	insideLine int
}

var (
	reLevelWord = regexp.MustCompile(`^(?:DEBUG[1-5]|LOG|LOG_SERVER_ONLY|COMMERROR|INFO|NOTICE|WARNING|WARNING_CLIENT_ONLY|ERROR|FATAL|PANIC|KERN_(?:EMERG|ALERT|CRIT|ERR|WARNING|NOTICE|INFO|DEBUG|CONT|DEFAULT)|LOG_(?:EMERG|ALERT|CRIT|ERR|WARNING|NOTICE|INFO|DEBUG))$`)
	reLevelName = regexp.MustCompile(`(?:^|_)(emerg|alert|crit|err|error|warn|warning|notice|info|dbg|debug|fatal|panic)(?:_ratelimited|_once|_inode|_inode_err|_file)?$`)
	reTableKey  = regexp.MustCompile(`^[A-Z][A-Z0-9]*_[A-Z0-9_]+$`)
	rePRI       = regexp.MustCompile(`^(?:PRI|SCN)([diouxX])`)
)

// translateCalls は訳のための包み。書式を受け取る呼び出しとしては数えない。
var translateCalls = map[string]bool{
	"_": true, "N_": true, "gettext": true, "gettext_noop": true, "dgettext": true, "dcgettext": true,
	"ngettext": true, "pgettext": true, "_T": true, "TEXT": true, "_TEXT": true, "__": true,
}

var notCalls = map[string]bool{"if": true, "while": true, "for": true, "switch": true, "sizeof": true, "return": true}

func isMacroName(w string) bool {
	hasLetter := false
	for i := 0; i < len(w); i++ {
		c := w[i]
		switch {
		case c >= 'A' && c <= 'Z':
			hasLetter = true
		case c >= '0' && c <= '9', c == '_':
		default:
			return false
		}
	}
	return hasLetter && len(w) >= 2
}

func isPunct(t search.CTok, s string) bool { return t.Kind == 'p' && t.Text == s }

func isBoundary(t search.CTok) bool {
	return t.Kind == 'P' || t.Kind == 'E' || isPunct(t, ";") || isPunct(t, "{") || isPunct(t, "}")
}

// logStatement は k 番目の字句（文字列）を含む書式と、その文を読む。書式は、隣り合う
// 文字列と、その間や前の文字列のマクロ（PRIu64、KERN_ERR、INT64_FORMAT）をつないだもの。
func logStatement(toks []search.CTok, k int) logStmt {
	gs, ge := k, k
	for gs > 0 {
		p := toks[gs-1]
		// 前の名前は文字列のマクロ（KERN_ERR "..."、"%" PRIu64 "..."）
		if p.Kind == 's' || p.Kind == 'i' && (isMacroName(p.Text) || rePRI.MatchString(p.Text) || gs >= 2 && toks[gs-2].Kind == 's') && (toks[gs].Kind == 's' || toks[gs].Kind == 'i') {
			gs--
			continue
		}
		break
	}
	for ge+1 < len(toks) {
		n := toks[ge+1]
		if n.Kind == 's' {
			ge++
			continue
		}
		// 文字列の後ろに直に続く名前は、文字列のマクロ（"%" PRIu64、pr_fmt の fmt）。
		// 呼び出し（後ろが ( ）は除く
		if n.Kind == 'i' && toks[ge].Kind == 's' && !(ge+2 < len(toks) && isPunct(toks[ge+2], "(")) {
			ge++
			continue
		}
		break
	}
	st := logStmt{groupStart: gs, line: toks[k].Line}
	for i := gs; i <= ge; i++ {
		if toks[i].Kind == 's' {
			st.line = toks[i].Line
			break
		}
	}
	// 書式を組む。マクロは置き場（\x01名前\x02）にしてから書式を読む
	var raw strings.Builder
	for i := gs; i <= ge; i++ {
		t := toks[i]
		if t.Kind == 's' {
			raw.WriteString(search.DecodeCString(t.Text))
			continue
		}
		w := t.Text
		switch {
		case strings.HasPrefix(w, "KERN_"):
			if st.level == "" {
				st.level = w
			}
		case rePRI.MatchString(w):
			// "%" PRIu64 は %llu（幅は値の形に関わらない）
			raw.WriteString("ll" + rePRI.FindStringSubmatch(w)[1])
		case w == "INT64_FORMAT":
			raw.WriteString("%lld")
		case w == "UINT64_FORMAT":
			raw.WriteString("%llu")
		case strings.HasSuffix(w, "_MODIFIER"):
			raw.WriteString("ll")
		default:
			raw.WriteString("\x01" + w + "\x02")
		}
	}
	st.parts = splitMacroParts(search.ParsePrintf(raw.String()))
	st.parts = normalizeParts(st.parts)
	for _, p := range st.parts {
		st.literal += len(p.Lit)
		if p.Spec != "" {
			st.specs++
			st.format += p.Spec
		} else {
			// 文字の % は書式の中では %% と書かれている。そのまま見せると "(%.1f%)" のように、
			// ソースに無い書式に見える
			st.format += strings.ReplaceAll(p.Lit, "%", "%%")
		}
	}
	// 文の始まりまで戻りながら、書式を囲む呼び出しを内側から集める
	start := gs
	for start > 0 && !isBoundary(toks[start-1]) {
		start--
	}
	st.stmtLine = toks[start].Line
	depth := 0
	for i := gs - 1; i >= start; i-- {
		switch {
		case isPunct(toks[i], ")"):
			depth++
		case isPunct(toks[i], "("):
			if depth > 0 {
				depth--
				continue
			}
			if i > 0 && toks[i-1].Kind == 'i' {
				w := toks[i-1].Text
				if !translateCalls[w] && !notCalls[w] {
					st.calls = append(st.calls, w)
					// 文の始まりは、いちばん外の呼び出しの行（前の波括弧の無い if は文の外）
					st.stmtLine = toks[i-1].Line
				}
			}
		}
	}
	end := ge
	for end+1 < len(toks) && !isBoundary(toks[end+1]) {
		end++
	}
	if st.level == "" {
		for i := start; i <= end; i++ {
			if toks[i].Kind == 'i' && reLevelWord.MatchString(toks[i].Text) {
				st.level = toks[i].Text
				break
			}
		}
	}
	if st.level == "" {
		for k := len(st.calls) - 1; k >= 0; k-- {
			if m := reLevelName.FindStringSubmatch(strings.ToLower(st.calls[k])); m != nil {
				st.level = m[1]
				break
			}
		}
	}
	if len(st.calls) == 0 {
		// 表の項目（{ERR_PACK(..., SSL_R_X), "text"}）。コードはその名前で出す
		for i := start; i <= end; i++ {
			if i >= gs && i <= ge {
				continue
			}
			if t := toks[i]; t.Kind == 'i' && reTableKey.MatchString(t.Text) && !(i+1 < len(toks) && isPunct(toks[i+1], "(")) {
				st.key = t.Text
			}
		}
	}
	return st
}

// splitMacroParts はマクロの置き場（\x01名前\x02）を、何でも入る値の置き場にする。
func splitMacroParts(ps []search.FmtPart) []search.FmtPart {
	var out []search.FmtPart
	for _, p := range ps {
		if p.Spec != "" || !strings.Contains(p.Lit, "\x01") {
			out = append(out, p)
			continue
		}
		s := p.Lit
		for s != "" {
			i := strings.Index(s, "\x01")
			if i < 0 {
				out = append(out, search.FmtPart{Lit: s})
				break
			}
			if i > 0 {
				out = append(out, search.FmtPart{Lit: s[:i]})
			}
			j := strings.Index(s[i:], "\x02")
			if j < 0 {
				break
			}
			out = append(out, search.FmtPart{Spec: "{" + s[i+1:i+j] + "}", Class: 's'})
			s = s[i+j+1:]
		}
	}
	return out
}

// normalizeParts は文字の部分の空白の並びを 1 つにまとめ、両端の空白（末尾の \n）を落とす。
func normalizeParts(ps []search.FmtPart) []search.FmtPart {
	var out []search.FmtPart
	for _, p := range ps {
		if p.Spec != "" {
			out = append(out, p)
			continue
		}
		l := p.Lit
		lead := l != "" && isSpaceByte(l[0])
		trail := l != "" && isSpaceByte(l[len(l)-1])
		l = strings.Join(strings.Fields(l), " ")
		if lead && l != "" {
			l = " " + l
		}
		if trail && l != "" {
			l += " "
		}
		if l == "" && p.Lit != "" {
			l = " "
		}
		if n := len(out); n > 0 && out[n-1].Spec == "" {
			out[n-1].Lit = strings.Join(strings.Fields(out[n-1].Lit+l), " ")
			continue
		}
		out = append(out, search.FmtPart{Lit: l})
	}
	// 両端の空白
	if n := len(out); n > 0 && out[0].Spec == "" {
		out[0].Lit = strings.TrimLeft(out[0].Lit, " ")
	}
	if n := len(out); n > 0 && out[n-1].Spec == "" {
		out[n-1].Lit = strings.TrimRight(out[n-1].Lit, " ")
	}
	kept := out[:0]
	for _, p := range out {
		if p.Spec != "" || p.Lit != "" {
			kept = append(kept, p)
		}
	}
	return kept
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// fmtMatch は書式とログの文の突き合わせの結果。
type fmtMatch struct {
	matched int
	full    bool
	whole   bool     // ログの文の文字がすべて書式の文字に合った（貼られたのが書式の一部でも）
	span    [2]int   // 一致した所の範囲（ログの文の中の位置）
	holes   [][2]int // 何でも入る値の置き場（%s、%pV）に入った所
}

type fmtSeg struct {
	lit    string
	before []search.FmtPart // 前の文字との間の値の置き場
}

type fmtOcc struct {
	s, e, n    int
	head, tail bool // ログの文の頭に後ろの一部だけ / 末尾に前の一部だけ見つかった
}

// matchFormat は書式の文字の部分を、ログの文の中に順に探す。並んだ 2 つの文字の
// 間は、その間の値の置き場の形（%d なら数）に合わなければならない。見つからない
// 文字の部分は飛ばしてよい（点数が減るだけ）。ログの文の頭と末尾では、文字の部分の
// 一部だけでもよい（貼られたのが文の一部のとき）。
func matchFormat(text string, parts []search.FmtPart, isFormat bool) fmtMatch {
	var segs []fmtSeg
	var pending []search.FmtPart
	for _, p := range parts {
		if p.Spec != "" {
			pending = append(pending, p)
			continue
		}
		segs = append(segs, fmtSeg{lit: p.Lit, before: pending})
		pending = nil
	}
	trailing := pending
	if len(segs) == 0 {
		return fmtMatch{}
	}
	occs := make([][]fmtOcc, len(segs))
	for i, sg := range segs {
		for from := 0; len(occs[i]) < logsiteMaxOccur; {
			j := strings.Index(text[from:], sg.lit)
			if j < 0 {
				break
			}
			s := from + j
			occs[i] = append(occs[i], fmtOcc{s: s, e: s + len(sg.lit), n: len(sg.lit)})
			from = s + 1
		}
		if len(sg.lit) > 3 {
			for k := len(sg.lit) - 1; k >= 3; k-- {
				if strings.HasPrefix(text, sg.lit[len(sg.lit)-k:]) {
					occs[i] = append(occs[i], fmtOcc{s: 0, e: k, n: k, head: true})
					break
				}
			}
			for k := len(sg.lit) - 1; k >= 3; k-- {
				if strings.HasSuffix(text, sg.lit[:k]) {
					occs[i] = append(occs[i], fmtOcc{s: len(text) - k, e: len(text), n: k, tail: true})
					break
				}
			}
		}
		// 貼られたのが文字の部分の途中だけ（"%s: Possible SYN flooding on port %pI4" に
		// "SYN flooding"）。頭とも末尾とも重ならないので、上の 2 つでは見つからない
		if len(text) >= 4 && len(text) < len(sg.lit) && strings.Contains(sg.lit, text) {
			occs[i] = append(occs[i], fmtOcc{s: 0, e: len(text), n: len(text), head: true, tail: true})
		}
	}
	type ref struct{ i, a int }
	best := make([][]int, len(segs))
	prev := make([][]ref, len(segs))
	top, topAt := 0, ref{-1, -1}
	for i := range segs {
		best[i] = make([]int, len(occs[i]))
		prev[i] = make([]ref, len(occs[i]))
		for a, oa := range occs[i] {
			v, pr := 0, ref{-1, -1}
			if !oa.head {
				for j := 0; j < i; j++ {
					for b, ob := range occs[j] {
						if ob.tail || ob.e > oa.s || best[j][b] <= v {
							continue
						}
						if j == i-1 && !gapFits(text[ob.e:oa.s], segs[i].before, isFormat) {
							continue
						}
						v, pr = best[j][b], ref{j, b}
					}
				}
			}
			best[i][a] = v + oa.n
			prev[i][a] = pr
			if best[i][a] > top {
				top, topAt = best[i][a], ref{i, a}
			}
		}
	}
	m := fmtMatch{matched: top}
	if topAt.i < 0 {
		return m
	}
	var chain []ref
	for r := topAt; r.i >= 0; r = prev[r.i][r.a] {
		chain = append([]ref{r}, chain...)
	}
	first, last := occs[chain[0].i][chain[0].a], occs[topAt.i][topAt.a]
	m.span = [2]int{first.s, last.e}
	full := len(chain) == len(segs)
	wild := func(ps []search.FmtPart) bool {
		for _, p := range ps {
			if p.Class == 's' {
				return true
			}
		}
		return false
	}
	if chain[0].i == 0 && wild(segs[0].before) {
		m.holes = append(m.holes, [2]int{0, first.s})
	}
	for k := 0; k < len(chain); k++ {
		o := occs[chain[k].i][chain[k].a]
		if o.head || o.tail {
			full = false
		}

		if k > 0 {
			po := occs[chain[k-1].i][chain[k-1].a]
			if chain[k].i == chain[k-1].i+1 && wild(segs[chain[k].i].before) {
				m.holes = append(m.holes, [2]int{po.e, o.s})
			}
		}
	}
	if topAt.i == len(segs)-1 && wild(trailing) {
		m.holes = append(m.holes, [2]int{last.e, len(text)})
	}
	m.full = full
	m.whole = top >= len(text)
	return m
}

var reSpecOnly = regexp.MustCompile(`^(?:%[-+ #0']*(?:\d+|\*)?(?:\.(?:\d+|\*)?)?(?:hh|h|ll|l|L|q|j|z|Z|t)?[A-Za-z]\w*\s*)+$`)

// gapFits は、並んだ 2 つの文字の部分の間（gap）が、その間の値の置き場に合うか。
func gapFits(gap string, specs []search.FmtPart, isFormat bool) bool {
	if len(specs) == 0 {
		return gap == ""
	}
	if isFormat && reSpecOnly.MatchString(gap) {
		return true
	}
	for _, p := range specs {
		if p.Class == 's' || p.Class == 'm' {
			return true
		}
	}
	if len(specs) == 1 && specs[0].Class == 'c' {
		return utf8.RuneCountInString(gap) == 1
	}
	g := strings.TrimSpace(gap)
	if g == "" {
		return false
	}
	ok := func(c byte, class byte) bool {
		switch class {
		case 'd':
			return c >= '0' && c <= '9' || c == '-' || c == '+'
		case 'x':
			return isHex(c) || c == 'x' || c == 'X'
		case 'f':
			return c >= '0' && c <= '9' || strings.IndexByte("+-.eEinfaINFAN", c) >= 0
		case 'c':
			return true
		}
		return false
	}
	for i := 0; i < len(g); i++ {
		fit := false
		for _, p := range specs {
			if ok(g[i], p.Class) {
				fit = true
				break
			}
		}
		if !fit {
			return false
		}
	}
	return true
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// betterCand は a が b より先に並ぶか。byScore が false なら、前置きの点数を足す前の
// 一致の数で比べる（前置きを出す側を選ぶとき）。最後は位置で決める（rg の返す順は揺れる）。
func betterCand(a, b *logCand, byScore bool) bool {
	sa, sb := a.match.matched, b.match.matched
	if byScore {
		sa, sb = a.score, b.score
	}
	if sa != sb {
		return sa > sb
	}
	if a.match.full != b.match.full {
		return a.match.full
	}
	// 値の置き場が少ないほうが、決まった文字の多い（より細かく合う）書式
	if a.st.specs != b.st.specs {
		return a.st.specs < b.st.specs
	}
	if ua, ub := a.st.literal-a.match.matched, b.st.literal-b.match.matched; ua != ub {
		return ua < ub
	}
	if a.file != b.file {
		return a.file < b.file
	}
	return a.st.line < b.st.line
}

// nestInside は、ある候補の一致がほかの候補の %s / %pV に入った所に収まるとき、
// 外側を前置きを出す側とみなし、内側の点数に足す（ext4 の __ext4_error_inode の
// "EXT4-fs error (device %s): ... %pV" の %pV に、呼んだ側の "reading directory ..." が入る）。
// 内側は呼び出しの中の書式に限る（表の項目は誰かに渡されて出るとは限らない）。
func nestInside(cs []logCand) {
	for i := range cs {
		cs[i].score = cs[i].match.matched
	}
	for i := range cs {
		b := &cs[i]
		if len(b.st.calls) == 0 || b.match.matched == 0 {
			continue
		}
		var best *logCand
		for j := range cs {
			a := &cs[j]
			if i == j || a.match.matched == 0 || best != nil && !betterCand(a, best, false) {
				continue
			}
			for _, h := range a.match.holes {
				if h[0] <= b.match.span[0] && b.match.span[1] <= h[1] {
					best = a
					break
				}
			}
		}
		if best != nil {
			b.insideFile, b.insideLine = best.file, best.st.line
			b.score += best.match.matched
		}
	}
}

func (e *Engine) logHit(c logCand) LogHit {
	h := LogHit{
		File: e.Rel(c.file), Line: c.st.line, Format: c.st.format, Level: c.st.level,
		Matched: c.match.matched, Literal: c.st.literal, Full: c.match.full, Score: c.score, Key: c.st.key,
	}
	if n := len(c.st.calls); n > 0 {
		h.Call = c.st.calls[n-1]
		if n > 1 {
			h.Inner = c.st.calls[0]
		}
	}
	if c.insideFile != "" {
		h.Inside = &Loc{File: e.Rel(c.insideFile), Line: c.insideLine}
	}
	for _, fr := range search.CachedFunctionRanges(c.file) {
		if fr.Start <= h.Line && h.Line <= fr.End {
			if fr.Table {
				h.Table = fr.Name
			} else {
				h.Func, h.FuncAt = fr.Name, search.NameLine(c.file, fr.Start, fr.Name)
			}
		}
	}
	if h.Func != "" {
		h.Key = "" // 関数の中の文字列は、その場で出している
	}
	return h
}

// logRaised は表の項目の名前を使う所を探す。ログの文に出ている名前（関数の名前）を
// 囲む関数の名前に持つ所を先に並べる（OpenSSL の "ssl3_get_record:wrong version number"）。
func (e *Engine) logRaised(ctx context.Context, h *LogHit, text string) {
	ms, err := search.Search(ctx, search.Options{
		Pattern: h.Key, Dir: e.Root, WordRegexp: true, CaseSensitive: true,
		FileGlob: logsiteGlob, ContextLines: -1, MaxPerFile: 100,
	})
	if err != nil {
		return
	}
	words := map[string]bool{}
	for _, w := range regexp.MustCompile(`\w+`).FindAllString(text, -1) {
		words[w] = true
		words[strings.ToUpper(w)] = true
	}
	// 先に、ログの文に出ている関数の中の所（または _F_<関数> を渡す所）、次に名前を
	// 渡して出す所、最後に名前を比べるだけの所（== PEM_R_NO_START_LINE）
	var rank [3][]LogRaise
	for _, m := range ms {
		rel := e.Rel(m.File)
		if rel == h.File && m.Line >= h.Line-3 && m.Line <= h.Line+3 {
			continue // 表の項目そのもの
		}
		r := LogRaise{File: rel, Line: m.Line, Text: clipText(stmtText(m.File, m.Line), 120)}
		for _, fr := range search.CachedFunctionRanges(m.File) {
			if fr.Start <= m.Line && m.Line <= fr.End && !fr.Table {
				r.Func = fr.Name
			}
		}
		if r.Func == "" {
			continue // ほかの表や #define の中
		}
		k := 1
		switch {
		case words[r.Func] || fNamed(r.Text, words):
			k = 0
		case strings.Contains(r.Text, "== "+h.Key) || strings.Contains(r.Text, "!= "+h.Key):
			k = 2
		}
		rank[k] = append(rank[k], r)
	}
	all := append(append(rank[0], rank[1]...), rank[2]...)
	h.RaisedTotal = len(all)
	if len(all) > logsiteRaisedShown {
		all = all[:logsiteRaisedShown]
	}
	h.Raised = all
}

// stmtText は line 行を含む文を、前の行から 1 行につないで返す（呼び出しの引数が
// 行をまたぐと、名前の行だけでは何の呼び出しか読めない）。
func stmtText(absFile string, line int) string {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return ""
	}
	from := line
	for from > 1 && from > line-4 {
		t := strings.TrimSpace(lines[from-2])
		if t == "" || strings.HasSuffix(t, ";") || strings.HasSuffix(t, "{") || strings.HasSuffix(t, "}") || strings.HasPrefix(t, "#") {
			break
		}
		from--
	}
	return collapseSpace(strings.Join(lines[from-1:line], " "))
}

// levelBonus は、ログの文の一致した所の外（前置き）に、その行の重さの語が出ていれば、
// その長さを返す。postgres の "ERROR:  could not open file" は ereport(ERROR, ...) が出す。
func levelBonus(text, level string, span [2]int) int {
	w := strings.TrimPrefix(strings.TrimPrefix(level, "KERN_"), "LOG_")
	if len(w) < 3 || strings.ToUpper(w) != w {
		return 0
	}
	for _, part := range []string{text[:span[0]], text[span[1]:]} {
		for _, f := range strings.FieldsFunc(part, func(r rune) bool { return !(r == '_' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') }) {
			if f == w {
				return len(w)
			}
		}
	}
	return 0
}

var reFuncCode = regexp.MustCompile(`\b[A-Z0-9]+_F_(\w+)`)

// fNamed は文に、ログの文に出ている関数の名前の印（SSL_F_SSL3_GET_RECORD）があるか。
func fNamed(stmt string, words map[string]bool) bool {
	for _, m := range reFuncCode.FindAllStringSubmatch(stmt, -1) {
		if words[m[1]] {
			return true
		}
	}
	return false
}
