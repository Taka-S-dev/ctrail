package engine

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// メッセージの番号やエラーの定数（`MSG_LOW_BATTERY`、`ERR_LOW_BATTERY`）から、定義と値、
// 画面に出る文（リソースや言語のファイル）、その名前を使う所までを 1 回で引く。文言は C の
// ソースの外（.rc、.mc、.properties、.resx など）にあり、C の索引からは見えない。

// MessageText は番号に付いた文 1 つ。
type MessageText struct {
	Name string `json:"name"`
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
	Lang string `json:"lang,omitempty"` // リソースに書かれた言語（LANG_JAPANESE なら JAPANESE）
	// ByValue は、名前ではなく同じ番号の文字列表の行であること（別のヘッダーの番号かもしれない）
	ByValue bool `json:"by_value,omitempty"`
}

// MessageUse は名前を使っている行。
type MessageUse struct {
	// Kind は使い方: passed / set / returned / compared / table / other
	Kind string `json:"kind"`
	To   string `json:"to,omitempty"` // passed のときの、渡している関数
	Ref
}

// MessageLink は、使っている行から文に届く所: 同じ並びの別の番号や文字列（`{ ERR_X, MSG_Y }`）か、
// 比べた後の数行にある番号。
type MessageLink struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
	// Near は、同じ並びではなく、比べた行とその後の数行にあること（字面の近さだけ）
	Near     bool          `json:"near,omitempty"`
	Name     string        `json:"name,omitempty"`     // 届いた番号
	Literals []string      `json:"literals,omitempty"` // 同じ並びに直に書いた文
	Texts    []MessageText `json:"texts,omitempty"`
}

type MessageResult struct {
	Name      string        `json:"name"`
	Value     string        `json:"value,omitempty"`
	Hex       string        `json:"hex,omitempty"`
	Def       *Loc          `json:"def,omitempty"`
	Texts     []MessageText `json:"texts"`
	Links     []MessageLink `json:"links,omitempty"`
	Uses      []MessageUse  `json:"uses"`
	Total     int           `json:"total,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	Hint      string        `json:"hint,omitempty"`
}

type MessageOptions struct {
	Name  string
	Dir   string
	Limit int
}

const (
	messageDefaultLimit = 100
	messageTextLimit    = 200
	messageNearLines    = 4
	messageLinkNames    = 200
)

// messageGlob は文言を置くファイル。
const messageGlob = "*.rc,*.rc2,*.dlg,*.mc,*.properties,*.ini,*.lng,*.lang,*.strings,*.resx,*.xml,*.json,*.po,*.csv,*.tsv,*.txt"

var (
	reQuoted     = regexp.MustCompile(`"((?:[^"\\]|\\.|"")*)"`)
	reRcLanguage = regexp.MustCompile(`^\s*LANGUAGE\s+(?:LANG_)?(\w+)`)
	reMcLanguage = regexp.MustCompile(`^\s*Language\s*=\s*(\w+)`)
	reKeyText    = regexp.MustCompile(`^\s*[=:,\t]\s*(\S.*)$`)
	reKeyQuoted  = regexp.MustCompile(`^\s*[=:,]?\s*"((?:[^"\\]|\\.|"")*)"`) // 名前のすぐ隣の文だけ
	reXMLText    = regexp.MustCompile(`>([^<>]+)<`)
	reConstName  = regexp.MustCompile(`\b[A-Z][A-Z0-9_]*_[A-Z0-9_]*[A-Z0-9]\b|\b[A-Z]{2,}[A-Z0-9]*\b`)
)

// Message は番号の名前から、値・文・使う所を返す。
func (e *Engine) Message(ctx context.Context, o MessageOptions) (MessageResult, error) {
	res := MessageResult{Name: o.Name, Texts: []MessageText{}, Uses: []MessageUse{}}
	if !reIdent.MatchString(o.Name) {
		return res, errors.New("pass the name of a message ID or an error constant (for a number use `value N`, for the text itself `logsite \"TEXT\"`)")
	}
	if o.Limit <= 0 {
		o.Limit = messageDefaultLimit
	}
	dir, err := e.Dir(o.Dir)
	if err != nil {
		return res, err
	}
	e.messageValue(ctx, &res)
	if res.Texts, err = e.messageTexts(ctx, dir, []string{o.Name}); err != nil {
		return res, err
	}
	if len(res.Texts) == 0 && res.Value != "" {
		if res.Texts, err = e.messageTextsByValue(ctx, dir, o.Name, res.Value); err != nil {
			return res, err
		}
	}
	refs, err := e.References(ctx, RefOptions{Word: o.Name, Dir: o.Dir, Limit: o.Limit})
	if err != nil {
		return res, err
	}
	res.Total, res.Truncated = refs.Total, refs.Truncated
	for _, r := range refs.Refs {
		if res.Def != nil && r.Line == res.Def.Line && exactFile(r.File, res.Def.File) {
			continue // enum の中の、その名前の定義
		}
		if u, ok := e.messageUse(r, o.Name); ok {
			res.Uses = append(res.Uses, u)
		}
	}
	if res.Links, err = e.messageLinks(ctx, dir, o.Name, res.Uses); err != nil {
		return res, err
	}
	switch {
	case res.Def == nil && len(res.Uses) == 0 && len(res.Texts) == 0:
		res.Hint = e.unknownNameHint(o.Name, "symbol", nil)
	case len(res.Texts) == 0 && len(res.Links) == 0:
		res.Hint = "no text found for it in the resource and language files (" + strings.ReplaceAll(messageGlob, ",", " ") + "); it may be built at run time or kept under another name or number"
	}
	return res, nil
}

// messageValue は名前の定義と値を入れる（#define か enum のメンバー）。
func (e *Engine) messageValue(ctx context.Context, res *MessageResult) {
	if en, err := e.Enum(ctx, res.Name); err == nil {
		for _, x := range en.Enums {
			for _, it := range x.Members {
				if it.Name == res.Name {
					res.Value, res.Hex = it.Value, it.Hex
					res.Def = &Loc{File: x.File, Line: it.Line}
					return
				}
			}
		}
	}
	if ms, err := e.Macros(ctx, []string{res.Name}); err == nil && len(ms) == 1 {
		res.Value, res.Hex, res.Def = ms[0].Value, ms[0].Hex, ms[0].Def
	}
}

// messageTexts は names のどれかに付いた文を、リソースと言語のファイルから引く。
func (e *Engine) messageTexts(ctx context.Context, dir string, names []string) ([]MessageText, error) {
	out := []MessageText{}
	if len(names) == 0 {
		return out, nil
	}
	found, err := search.SearchHits(ctx, search.Options{
		Pattern: `\b(?:` + strings.Join(names, "|") + `)\b`, Dir: dir, Regex: true, CaseSensitive: true,
		FileGlob: messageGlob, ContextLines: -1, MaxResults: messageTextLimit,
	})
	if err != nil {
		return nil, err
	}
	search.SortMatches(found.Matches)
	for _, m := range found.Matches {
		lines, err := search.CachedLines(m.File)
		if err != nil || m.Line < 1 || m.Line > len(lines) {
			continue
		}
		for _, n := range names {
			loc := regexp.MustCompile(`\b` + n + `\b`).FindStringIndex(lines[m.Line-1])
			if loc == nil {
				continue
			}
			for _, t := range resourceTexts(lines, m.Line, loc, strings.ToLower(filepath.Ext(m.File))) {
				t.Name, t.File = n, e.Rel(m.File)
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// messageTextsByValue は、文字列表に番号で書いた行（`101 "..."`）を .rc から引く。
func (e *Engine) messageTextsByValue(ctx context.Context, dir, name, value string) ([]MessageText, error) {
	out := []MessageText{}
	if _, err := strconv.ParseUint(value, 10, 32); err != nil {
		return out, nil
	}
	found, err := search.SearchHits(ctx, search.Options{
		Pattern: `^\s*` + value + `\s*,?\s*"`, Dir: dir, Regex: true, CaseSensitive: true,
		FileGlob: "*.rc,*.rc2", ContextLines: -1, MaxResults: messageTextLimit,
	})
	if err != nil {
		return nil, err
	}
	search.SortMatches(found.Matches)
	for _, m := range found.Matches {
		lines, err := search.CachedLines(m.File)
		if err != nil || m.Line < 1 || m.Line > len(lines) {
			continue
		}
		if q := reQuoted.FindStringSubmatch(lines[m.Line-1]); q != nil {
			out = append(out, MessageText{Name: name, File: e.Rel(m.File), Line: m.Line, Text: q[1], Lang: rcLanguage(lines, m.Line), ByValue: true})
		}
	}
	return out, nil
}

// resourceTexts は、line 行の at の位置にある名前に付いた文を、ファイルの種類ごとの書き方で読む。
func resourceTexts(lines []string, line int, at []int, ext string) []MessageText {
	l := lines[line-1]
	before, after := l[:at[0]], l[at[1]:]
	one := func(line int, text string) []MessageText {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []MessageText{{Line: line, Text: strings.TrimSpace(text)}}
	}
	next := ""
	if line < len(lines) {
		next = strings.TrimSpace(lines[line])
	}
	switch ext {
	case ".mc":
		if !strings.HasPrefix(strings.TrimSpace(before), "SymbolicName") {
			return nil
		}
		return mcTexts(lines, line)
	case ".po":
		if strings.HasPrefix(strings.TrimSpace(before), "msgid") && strings.HasPrefix(next, "msgstr") {
			if q := reQuoted.FindStringSubmatch(next); q != nil {
				return one(line+1, q[1])
			}
		}
		return nil
	case ".xml", ".resx":
		for i := line; i < line+4 && i <= len(lines); i++ {
			s := lines[i-1]
			if i == line {
				s = after
			}
			if m := reXMLText.FindStringSubmatch(s); m != nil && strings.TrimSpace(m[1]) != "" {
				return one(i, m[1])
			}
		}
		return nil
	case ".rc", ".rc2", ".dlg":
		lang := rcLanguage(lines, line)
		var out []MessageText
		if q := reQuoted.FindStringSubmatch(after); q != nil {
			out = one(line, q[1])
		} else if t := strings.Trim(after, " \t,"); t == "" && strings.HasPrefix(next, `"`) {
			// 長い名前の後で改行して、次の行に文を書く
			if q := reQuoted.FindStringSubmatch(next); q != nil {
				out = one(line+1, q[1])
			}
		} else if q := reQuoted.FindStringSubmatch(before); q != nil {
			out = one(line, q[1]) // `LTEXT "文", IDC_X, 7, 7, ...`
		}
		for i := range out {
			out[i].Lang = lang
		}
		return out
	}
	// `"NAME": "text"`、`NAME = text`、`NAME,text`
	after = strings.TrimPrefix(after, `"`)
	// JSON のカンマは次の項目への区切りで、名前と文の間には来ない
	if ext == ".json" && strings.HasPrefix(strings.TrimSpace(after), ",") {
		return nil
	}
	if q := reKeyQuoted.FindStringSubmatch(after); q != nil {
		return one(line, q[1])
	}
	if b := strings.TrimSpace(before); b == "" || b == `"` {
		if m := reKeyText.FindStringSubmatch(after); m != nil {
			return one(line, m[1])
		}
	}
	return nil
}

// rcLanguage は .rc の line 行に効いている LANGUAGE の指定。
func rcLanguage(lines []string, line int) string {
	for i := line; i >= 1; i-- {
		if m := reRcLanguage.FindStringSubmatch(lines[i-1]); m != nil {
			return m[1]
		}
	}
	return ""
}

// mcTexts は .mc の SymbolicName の後ろに並ぶ、言語ごとの文（`Language=` から `.` だけの行まで）。
func mcTexts(lines []string, line int) []MessageText {
	var out []MessageText
	for i := line + 1; i <= len(lines); i++ {
		l := strings.TrimSpace(lines[i-1])
		if strings.HasPrefix(l, "MessageId") || strings.HasPrefix(l, "SymbolicName") {
			break
		}
		m := reMcLanguage.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		var text []string
		start := i + 1
		for i++; i <= len(lines) && strings.TrimSpace(lines[i-1]) != "."; i++ {
			text = append(text, strings.TrimSpace(lines[i-1]))
		}
		if t := strings.TrimSpace(strings.Join(text, " ")); t != "" {
			out = append(out, MessageText{Line: start, Text: t, Lang: m[1]})
		}
	}
	return out
}

// messageUse は参照の 1 行を、名前の使い方で分ける。定義の行は false。
func (e *Engine) messageUse(r Ref, name string) (MessageUse, bool) {
	u := MessageUse{Kind: "other", Ref: r}
	abs := e.Abs(r.File)
	code := r.Text
	if lines, err := search.CachedLines(abs); err == nil && r.Line >= 1 && r.Line <= len(lines) {
		code = search.CodeLines(lines)[r.Line-1]
	}
	if regexp.MustCompile(`^\s*#\s*define\s+` + name + `\b`).MatchString(code) {
		return u, false
	}
	q := `\b` + name + `\b`
	has := func(pat string) bool { return regexp.MustCompile(pat).MatchString(code) }
	switch {
	case has(`\bcase\s+\(?\s*` + q), has(`(?:[=!]=|[<>]=?)\s*\(?\s*` + q), has(q + `\s*\)?\s*(?:[=!]=|[<>]=?)`):
		u.Kind = "compared"
	case has(`\breturn\b[^;]*` + q):
		u.Kind = "returned"
	case r.Func == "", inTable(abs, r.Line):
		u.Kind = "table"
	default:
		fn, _, ok := passedAt(code, name)
		if !ok {
			// 呼び出しが前の行から続いている。文の境目より後ろだけを見る
			around := callTextAround(abs, r.Line)
			if i := strings.LastIndexAny(around[:max(strings.Index(around, name), 0)], ";{}"); i >= 0 {
				around = around[i+1:]
			}
			fn, _, ok = passedAt(around, name)
		}
		switch {
		case ok:
			u.Kind, u.To = "passed", fn
		case has(`[^=!<>]=\s*[^=;][^;]*` + q), has(`[^=!<>]=\s*` + q):
			u.Kind = "set"
		case has(`\{[^}]*` + q):
			u.Kind = "table"
		}
	}
	return u, true
}

// messageLinks は、使っている行から別の番号や文字列を通って文に届く所を返す。
func (e *Engine) messageLinks(ctx context.Context, dir, name string, uses []MessageUse) ([]MessageLink, error) {
	type place struct {
		MessageLink
		names []string
	}
	var places []place
	var all []string
	seen := map[string]bool{}
	for _, u := range uses {
		if u.Kind != "table" && u.Kind != "compared" {
			continue
		}
		lines, err := search.CachedLines(e.Abs(u.File))
		if err != nil || u.Line < 1 || u.Line > len(lines) {
			continue
		}
		p := place{MessageLink: MessageLink{File: u.File, Line: u.Line, Text: strings.TrimSpace(lines[u.Line-1])}}
		text := rowAround(lines[u.Line-1], name)
		if u.Kind == "compared" {
			p.Near = true
			text = afterCheck(lines, u.Line, name)
		} else {
			for _, q := range reQuoted.FindAllStringSubmatch(text, -1) {
				if strings.TrimSpace(q[1]) != "" {
					p.Literals = append(p.Literals, q[1])
				}
			}
		}
		bare := reQuoted.ReplaceAllString(text, "")
		for _, at := range reConstName.FindAllStringIndex(bare, -1) {
			n := bare[at[0]:at[1]]
			// `PACK(LIB, ERR_X)` の PACK は番号ではなくマクロ
			if n == name || n == "NULL" || strings.HasPrefix(strings.TrimLeft(bare[at[1]:], " \t"), "(") {
				continue
			}
			p.names = append(p.names, n)
			if !seen[n] && len(all) < messageLinkNames {
				seen[n] = true
				all = append(all, n)
			}
		}
		places = append(places, p)
	}
	texts, err := e.messageTexts(ctx, dir, all)
	if err != nil {
		return nil, err
	}
	byName := map[string][]MessageText{}
	for _, t := range texts {
		byName[t.Name] = append(byName[t.Name], t)
	}
	var out []MessageLink
	for _, p := range places {
		if len(p.Literals) > 0 {
			out = append(out, p.MessageLink)
		}
		done := map[string]bool{}
		for _, n := range p.names {
			if done[n] || len(byName[n]) == 0 {
				continue
			}
			done[n] = true
			l := p.MessageLink
			l.Literals, l.Name, l.Texts = nil, n, byName[n]
			out = append(out, l)
		}
	}
	return out, nil
}

// rowAround は、行の中で name を囲む一番内側の { } の中身（無ければ行の全体）。
// `{ERR_PACK(LIB, 0, ERR_X), "text"}` のように、番号がマクロの中にあっても並びの全体を見る。
func rowAround(l, name string) string {
	at := strings.Index(l, name)
	if at < 0 {
		return l
	}
	depth := 0
	for i := at; i >= 0; i-- {
		switch l[i] {
		case '}':
			depth++
		case '{':
			if depth > 0 {
				depth--
				continue
			}
			d := 0
			for k := i; k < len(l); k++ {
				switch l[k] {
				case '{':
					d++
				case '}':
					if d--; d == 0 {
						return l[i+1 : k]
					}
				}
			}
			return l[i+1:]
		}
	}
	return l
}

// inTable は abs の line 行が、関数の外の表の初期化子の中か。
func inTable(abs string, line int) bool {
	for _, fr := range search.CachedFunctionRanges(abs) {
		if fr.Table && fr.Start <= line && line <= fr.End {
			return true
		}
	}
	return false
}

// afterCheck は、比べた行の name より後ろと、name のときに実行される後の数行: case なら次の
// case か break まで、if なら { } の中か次の 1 文。`!= name` の後ろは name のときではないので空。
func afterCheck(lines []string, line int, name string) string {
	l := lines[line-1]
	if i := strings.Index(l, name); i >= 0 {
		l = l[i+len(name):]
	}
	if regexp.MustCompile(`!=\s*\(?\s*`+name+`\b`).MatchString(lines[line-1]) || strings.HasPrefix(strings.TrimSpace(l), "!=") {
		return ""
	}
	isCase := regexp.MustCompile(`\bcase\b[^:]*\b` + name + `\b`).MatchString(lines[line-1])
	block := isCase || strings.Contains(l, "{") || line < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[line]), "{")
	text := []string{l}
	if !block && strings.Contains(l, ";") || strings.Contains(l, "break;") || strings.Contains(l, "return") {
		return l
	}
	for i := line + 1; i <= len(lines) && i <= line+messageNearLines; i++ {
		t := strings.TrimSpace(lines[i-1])
		if strings.HasPrefix(t, "case ") || strings.HasPrefix(t, "default") || strings.HasPrefix(t, "}") {
			break
		}
		text = append(text, t)
		if !block && strings.Contains(t, ";") || strings.Contains(t, "break;") || strings.HasPrefix(t, "return") {
			break
		}
	}
	return strings.Join(text, "\n")
}
