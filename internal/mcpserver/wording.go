package mcpserver

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// 答えの hint や注意、誤りの文は CLI と共通で、コマンド行の書き方（--dir、
// `ctrail index --update`、`callers X --depth 3`）で書いてある。MCP のエージェントには
// ツールの引数の名前で見せる（dir、index {"update":true}、callers {"word":"X","depth":3}）。
// 読み替えるのは、説明の行（hint: や note: で始まる行、"..." で始まる行）と、決まった
// 言い回しだけ。ソースの行（行番号や場所で始まる行）は -- を含んでいても書き換えない。

// proseHead は説明の行の書き出し（字下げを除いて）。
var proseHead = []string{"hint:", "hints:", "warning:", "note:", "notes:", "next:", "...", "not counted:", "(", "stopped", "The ", "C/C++ files", "code in ", "error", "callees: partial", "callers: partial"}

// flagNames は CLI の引数の名前のうち、MCP で名前の違うもの。ほかは - を _ にするだけ。
var flagNames = map[string]string{
	"enc":    "encoding",
	"pair":   "pairs",
	"define": "defines",
	"undef":  "undefs",
}

// listArgs は MCP で配列を取る引数（--define X は defines=["X"] と書く）。
var listArgs = map[string]bool{"defines": true, "undefs": true, "level": true, "pairs": true, "keep": true, "words": true, "names": true, "config": true}

// wordArg はコマンドの最初の位置の引数を、MCP のどの引数で渡すか。
var wordArg = map[string]string{
	"callers": "word", "callees": "word", "refs": "word", "body": "word", "context": "word",
	"locks": "word", "raises": "word", "exits": "word", "impact": "word", "def": "words",
	"macro": "names", "enum": "name", "message": "name", "members": "type", "value": "value", "states": "var",
	"sym": "pattern", "search": "pattern",
}

var (
	reBacktick = regexp.MustCompile("`(?:ctrail )?([a-z_]+)((?: [^`]*)?)`")
	reReadSpan = regexp.MustCompile(`\(read ([^\s():]+):(\d+)-(\d+)\)`)
	reFlag     = regexp.MustCompile(`(^|[\s(/,;\x60])--([a-z][a-z-]*)((?: [^\s,;)]+)?)`)
	// 説明の行でない行にも出る、決まった言い回し
	inlinePhrases = []*regexp.Regexp{
		regexp.MustCompile(`more from --offset \d+`),
		regexp.MustCompile(`pass --kind`),
		regexp.MustCompile(`\(--held shows what each holds\)`),
		regexp.MustCompile(`\(callers --arg \d+\)`),
		regexp.MustCompile(`\(--json\)`),
		regexp.MustCompile(`raise --top`),
		regexp.MustCompile(`--limit shows more`),
		regexp.MustCompile(`\(--steps shows each\)`),
	}
	// render.Fit の知らせ: "... output cut at N characters: M more line(s) not shown"、続けて
	// ディレクトリごとの内訳（字下げした行）と、"... " で始まる絞り方の行
	reCutLine = regexp.MustCompile(`^\.\.\. output cut at (\d+) characters: (\d+) more line\(s\) not shown`)
	reNumLine = regexp.MustCompile(`^\s*(\d+)\t`)
)

// wordingFor はツール tool の答えの文 s を MCP の書き方に直す。isErr なら全体が説明の文。
func (r *registry) wordingFor(tool, s string, isErr bool) string {
	if isErr {
		return r.prose(tool, s)
	}
	if isJSON(s) {
		return r.jsonWording(tool, s)
	}
	lines := strings.Split(s, "\n")
	advice := -1 // 書き直した絞り方の行（ほかの書き直しに掛けない）
	for i, l := range lines {
		if i == advice {
			continue
		}
		if reCutLine.MatchString(l) {
			for j := i + 1; j < len(lines); j++ {
				if strings.HasPrefix(lines[j], "... ") {
					lines[j] = "... " + r.cutAdvice(tool, lines[:i])
					advice = j
					break
				}
			}
			continue
		}
		t := strings.TrimLeft(l, " \t")
		// status の hint は行頭の "- "（字下げした "- " は差分の行のことがあるので見ない）
		prose := strings.HasPrefix(l, "- ")
		for _, h := range proseHead {
			if strings.HasPrefix(t, h) {
				prose = true
				break
			}
		}
		if prose {
			lines[i] = r.prose(tool, l)
			continue
		}
		for _, re := range inlinePhrases {
			l = re.ReplaceAllStringFunc(l, func(p string) string { return r.flags(tool, p) })
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

// prose は説明の文の中の CLI の書き方を全部読み替える。
func (r *registry) prose(tool, s string) string {
	s = reReadSpan.ReplaceAllString(s, `(read {"file":"$1","start":$2,"end":$3})`)
	s = reBacktick.ReplaceAllStringFunc(s, func(m string) string {
		sm := reBacktick.FindStringSubmatch(m)
		if c, ok := r.call(sm[1], strings.TrimSpace(sm[2])); ok {
			return c
		}
		return m
	})
	s = r.flags(tool, s)
	s = strings.ReplaceAll(s, "max-chars must be", "max_chars must be")
	s = strings.ReplaceAll(s, "FILE:LINE", "file and line")
	s = strings.ReplaceAll(s, "or pass --root", "or start the server with that tree as its root")
	return s
}

// flags は --name [VALUE] を MCP の引数の書き方にする。
func (r *registry) flags(tool, s string) string {
	return reFlag.ReplaceAllStringFunc(s, func(m string) string {
		sm := reFlag.FindStringSubmatch(m)
		lead, name, val := sm[1], sm[2], strings.TrimSpace(sm[3])
		switch name {
		case "root", "watch", "version":
			return m
		case "at":
			return lead + "file and line" + sm[3]
		case "diff":
			return lead + "the impact_diff tool" + sm[3]
		}
		arg := argName(name)
		typ := r.argType(tool, arg)
		if typ == "" {
			return m // ctrail の引数ではない（C の --x など）
		}
		v, rest := valueOf(val)
		switch {
		case typ == "boolean":
			return lead + arg + "=true" + sm[3]
		case v == "":
			return lead + arg + sm[3]
		case listArgs[arg]:
			return lead + arg + "=[" + quote(v) + "]" + rest
		case typ == "object":
			k, val, _ := strings.Cut(v, "=")
			return lead + arg + "={" + quote(k) + ":" + quote(val) + "}" + rest
		case typ == "integer":
			return lead + arg + "=" + v + rest
		default:
			return lead + arg + "=" + quote(v) + rest
		}
	})
}

// valueOf は --flag の後ろの語が値なら返す（数、"..."、NAME=VALUE、大文字の名前、inner/outer）。
func valueOf(s string) (v, rest string) {
	if s == "" {
		return "", ""
	}
	switch {
	case strings.HasPrefix(s, `"`):
		return strings.Trim(s, `"`), ""
	case regexp.MustCompile(`^-?\d+$`).MatchString(s), s == "N",
		regexp.MustCompile(`^[A-Z][A-Z0-9_]*(?:=\S*|\[=VALUE\])?$`).MatchString(s),
		s == "inner", s == "outer", strings.Contains(s, "="):
		return s, ""
	}
	return "", ""
}

func quote(v string) string {
	if v == "N" || regexp.MustCompile(`^-?\d+$`).MatchString(v) {
		return v
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func argName(flag string) string {
	if n, ok := flagNames[flag]; ok {
		return n
	}
	return strings.ReplaceAll(flag, "-", "_")
}

// argType は引数 arg の型。このツールに無ければ、ほかのツールで探す（hint が別のツールを
// 勧めることがある）。どこにも無ければ ""。
func (r *registry) argType(tool, arg string) string {
	if t := r.tools[tool]; t != nil {
		if a := t.arg(arg); a != nil {
			return a.Type
		}
	}
	if arg == "max_chars" || arg == "json" {
		return map[string]string{"max_chars": "integer", "json": "boolean"}[arg]
	}
	for _, t := range r.tools {
		if a := t.arg(arg); a != nil {
			return a.Type
		}
	}
	return ""
}

// call は `ctrail index --update` や `callers X --depth 3` を index {"update":true} や
// callers {"word":"X","depth":3} にする。知らないコマンドなら ok=false。
func (r *registry) call(cmd, rest string) (string, bool) {
	if cmd == "structure" && strings.Contains(rest, "--build") {
		return `index {"only":"structure"}`, true
	}
	t := r.tools[cmd]
	if t == nil {
		return "", false
	}
	var b bytes.Buffer
	b.WriteString(cmd)
	var kv []string
	add := func(k, v string) { kv = append(kv, quote(k)+":"+v) }
	f := strings.Fields(rest)
	for i := 0; i < len(f); i++ {
		w := f[i]
		if strings.HasPrefix(w, "--") {
			arg := argName(strings.TrimPrefix(w, "--"))
			a := t.arg(arg)
			if a == nil {
				return "", false
			}
			if a.Type == "boolean" {
				add(arg, "true")
				continue
			}
			if i+1 < len(f) {
				i++
				v := quote(f[i])
				if a.Type == "array" {
					v = "[" + v + "]"
				}
				add(arg, v)
			}
			continue
		}
		// 位置の引数。FILE:LINE は file と line、FILE:A-B は file と start/end
		if file, ln, ok := strings.Cut(w, ":"); ok && t.arg("file") != nil {
			add("file", quote(file))
			if a, b, ok := strings.Cut(ln, "-"); ok && t.arg("start") != nil {
				add("start", quote(a))
				add("end", quote(b))
			} else {
				add("line", quote(ln))
			}
			continue
		}
		if wa, ok := wordArg[cmd]; ok && len(kv) == 0 {
			v := quote(w)
			if listArgs[wa] {
				v = "[" + v + "]"
			}
			add(wa, v)
			continue
		}
		return "", false
	}
	if len(kv) == 0 {
		// 引数の無い `path` は、何を渡すかを言っていない（文の中のコマンドの名前）。{} と
		// 書くと、引数なしで呼べるように読める
		return "the " + cmd + " tool", true
	}
	b.WriteString(" {" + strings.Join(kv, ",") + "}")
	return b.String(), true
}

// cutAdvice は文章を切った知らせの後の絞り方の行を、このツールで続きを得る方法にする。
// read なら次の start、ほかはこのツールにある絞り込みの引数を挙げる。
func (r *registry) cutAdvice(tool string, before []string) string {

	if tool == "read" {
		for i := len(before) - 1; i >= 0; i-- {
			if m := reNumLine.FindStringSubmatch(before[i]); m != nil {
				n, _ := strconv.Atoi(m[1])
				return "continue with start=" + strconv.Itoa(n+1)
			}
		}
	}
	var ks []string
	if t := r.tools[tool]; t != nil {
		for _, k := range []string{"dir", "scope", "focus", "glob", "filter", "group", "depth", "limit", "top", "level", "prefix", "offset", "start", "end"} {
			if t.arg(k) != nil {
				ks = append(ks, k)
			}
		}
	}
	if len(ks) == 0 {
		return "narrow the question, or raise max_chars (0 = no cap)"
	}
	return "narrow the question (" + strings.Join(ks, ", ") + "), or raise max_chars (0 = no cap)"
}

// proseKeys は JSON の答えのうち、説明の文が入る欄。
var proseKeys = map[string]bool{"hint": true, "hints": true, "note": true, "notes": true, "warning": true, "warnings": true}

// jsonWording は JSON の答えの、説明の欄の文字列だけを読み替える（並びと形は変えない）。
func (r *registry) jsonWording(tool, s string) string {
	var out strings.Builder
	type frame struct {
		obj   bool
		key   string
		isKey bool // 次の文字列がキー
	}
	var st []frame
	i := 0
	for i < len(s) {
		c := s[i]
		switch c {
		case '{':
			st = append(st, frame{obj: true, isKey: true})
		case '[':
			key := ""
			if len(st) > 0 {
				key = st[len(st)-1].key
			}
			st = append(st, frame{key: key})
		case '}', ']':
			if len(st) > 0 {
				st = st[:len(st)-1]
			}
		case ',':
			if len(st) > 0 && st[len(st)-1].obj {
				st[len(st)-1].isKey = true
			}
		case '"':
			j := i + 1
			for j < len(s) && s[j] != '"' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			lit := s[i : j+1]
			if len(st) > 0 {
				f := &st[len(st)-1]
				if f.obj && f.isKey {
					var k string
					_ = json.Unmarshal([]byte(lit), &k)
					f.key, f.isKey = k, false
				} else if proseKeys[f.key] {
					var v string
					if json.Unmarshal([]byte(lit), &v) == nil {
						if nv := r.prose(tool, v); nv != v {
							var b bytes.Buffer
							enc := json.NewEncoder(&b)
							enc.SetEscapeHTML(false)
							_ = enc.Encode(nv)
							lit = strings.TrimRight(b.String(), "\n")
						}
					}
				}
			}
			out.WriteString(lit)
			i = j + 1
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}
