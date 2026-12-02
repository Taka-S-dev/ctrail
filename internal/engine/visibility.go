package engine

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 同じ名前の関数がツリーに何個もある（Linux の static な probe、ドライバごとの
// init）。呼び出し元を名前だけで集めると、別のファイルの同名の関数を呼んでいる所まで
// 混ざる。C のリンケージの規則で、呼び出しがどの定義に届くかを決める:
//
//   - static の関数は、そのファイルの中からしか呼べない
//   - ヘッダーの static（static inline）は、そのヘッダーを取り込むファイルから呼べる
//     （呼ぶ側のファイルから #include を辿って取り込みが見えたときだけ確かとする）
//   - それ以外の呼び出しは、外部リンケージの定義に届く
//
// 名前は `name@file` で、どの定義かを指せる（file は root からの相対で、末尾が
// 合えばよい）。

// funcDef は関数の定義1つと、内部リンケージ（static）か。
type funcDef struct {
	File   string // root からの相対
	Line   int
	Static bool
}

// isHeader はヘッダーか取り込み断片（.inc / .inl）か（search.KindOf）。
func isHeader(rel string) bool {
	k := search.KindOf(rel)
	return k == search.KindHeader || k == search.KindFragment
}

// splitQualified は `name@file` を名前とファイルに分ける。@ が無ければ file は空。
func splitQualified(word string) (name, file string) {
	if i := strings.Index(word, "@"); i > 0 {
		return word[:i], filepath.ToSlash(word[i+1:])
	}
	return word, ""
}

// sameFile は相対パス rel が file（root からの相対、または末尾）を指すか。
// 大文字小文字はファイルシステムが区別しないときだけ畳む（search.PathHasSuffix）。
func sameFile(rel, file string) bool { return search.PathHasSuffix(rel, file) }

// exactFile は root からの相対パスどうしが同じファイルか。末尾が合うだけでは同じにしない
// （Linux の lib/x.c と tools/lib/x.c）。
func exactFile(a, b string) bool { return search.SamePath(a, b) }

var reStaticWord = regexp.MustCompile(`\bstatic\b`)

// declHeadLines は宣言の始まりを探して遡る行数の上限。属性・戻り値の型・コメントで
// 何行に分かれても届き、境界の見えないファイルの頭まで読み続けない長さ。
const declHeadLines = 40

// isStaticDef は file の line 行から始まる関数の定義が static かを返す。戻り値の型が
// 前の行に分かれている（`static int\nfoo(void)`）ことがあるので、宣言の始まりまで遡る。
func isStaticDef(abs string, line int) bool {
	lines, err := search.CachedLines(abs)
	if err != nil {
		return false
	}
	return isStaticIn(lines, line)
}

// isStaticIn は isStaticDef の、読んだ行を渡す形（ファイルの関数を全部見るとき用）。
// 名前の行から、前の宣言の終わり（; { }）か # の行まで字句として遡り、その間に static の
// 語があるかを見る。決まった行数だけ戻ると、`static` と名前の間に属性や戻り値の型の行が
// 何行も入る宣言（`static\n__attribute__((cold))\nint\nhelper(void)`）を外部リンケージと
// 取り違え、別のファイルの呼び出し元まで混ざる。
func isStaticIn(lines []string, line int) bool {
	head, ok := declHead(lines, line)
	return ok && reStaticWord.MatchString(head)
}

// declHead は line 行の名前より前にある、同じ宣言の字句（コメントと括弧の中を落としたもの）を
// 返す。宣言の始まりが上限の行数の中に見えなければ ok が false。
func declHead(lines []string, line int) (string, bool) {
	if line < 1 || line > len(lines) {
		return "", false
	}
	// 名前の行は最初の ( より前だけを見る（引数の中の static は無い）
	first := stripLineComments(lines[line-1])
	if j := strings.Index(first, "("); j >= 0 {
		first = first[:j]
	}
	parts := []string{first}
	inComment := false // 後ろから読んでいて、/* ... */ の中にいる
	found := false
	i := line - 1
	for ; i >= 1 && i >= line-declHeadLines; i-- {
		text := lines[i-1]
		if inComment {
			j := strings.LastIndex(text, "/*")
			if j < 0 {
				continue
			}
			text, inComment = text[:j], false
		}
		if strings.HasPrefix(strings.TrimSpace(text), "#") {
			found = true // 前処理の行は宣言の一部ではない
			break
		}
		// 空の行の上が、; の無いマクロの呼び出しで終わる行（`static DEF_SCSI_QCMD(f)`）なら、
		// そこは前の宣言の終わり。その static はこの関数のものではない
		if strings.TrimSpace(text) == "" && macroCallAbove(lines, i-1) {
			found = true
			break
		}
		// 行の頭の側で開いたまま終わるコメント（`int x; /* ...` の続きを後ろから読む形）
		if j := strings.LastIndex(text, "*/"); j >= 0 && !strings.Contains(text[j:], "/*") {
			if k := strings.LastIndex(text[:j], "/*"); k < 0 {
				text, inComment = text[j+2:], true
			}
		}
		text = stripLineComments(text)
		if j := strings.LastIndexAny(text, ";{}"); j >= 0 {
			parts = append(parts, text[j+1:])
			found = true
			break
		}
		parts = append(parts, text)
	}
	if i < 1 {
		found = true // ファイルの頭まで遡った
	}
	if !found {
		return "", false
	}
	var b strings.Builder
	for i := len(parts) - 1; i >= 0; i-- {
		b.WriteString(parts[i])
		b.WriteByte(' ')
	}
	return dropParens(b.String()), true
}

// stripLineComments は 1 行の中で閉じている /* ... */ と、// から後ろを落とす。
func stripLineComments(s string) string {
	for {
		i := strings.Index(s, "/*")
		if i < 0 {
			break
		}
		j := strings.Index(s[i+2:], "*/")
		if j < 0 {
			s = s[:i]
			break
		}
		s = s[:i] + " " + s[i+2+j+2:]
	}
	if i := strings.Index(s, "//"); i >= 0 {
		s = s[:i]
	}
	return s
}

// dropParens は括弧の中身を落とす（`__attribute__((section("static")))` や、前に残った
// マクロの引数の static を数えない）。
func dropParens(s string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case depth == 0:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// linkage はある名前の関数定義と、呼び出しがどの定義に届くかの判定の控え。
type linkage struct {
	defs []funcDef
}

// linkageOf は name の関数定義を集める（同じ Engine の中で使い回す）。
func (e *Engine) linkageOf(ctx context.Context, name string) *linkage {
	g := e.derivedGen()
	if v, ok := e.linkages.Load(name); ok {
		return v.(*linkage)
	}
	l := &linkage{}
	// 索引だけを引く。定義の検索（Definition）は、索引に無い名前でツリー全体を
	// 文字で探しにいくので、呼び出し元を引くたびに払うには重い。索引に無ければ
	// 絞らない（今までどおり名前で集める）
	for _, h := range e.indexDefs(ctx, name) {
		if h.Kind != "func" {
			continue
		}
		abs := e.Abs(h.File)
		// 今のファイルで確かめられない行は数えない（別の関数の static を読んでしまう）
		line, ok := indexLine(abs, name, h)
		if !ok {
			continue
		}
		l.defs = append(l.defs, funcDef{File: e.Rel(abs), Line: line, Static: isStaticDef(abs, line)})
	}
	return e.storeDerived(&e.linkages, g, name, l).(*linkage)
}

// indexDefs は名前の定義を索引だけから引く。索引に無い名前でツリー全体を文字で探しに
// いかない（何度も引く所で使う）。ctags を先に引く: tags の二分探索で済み、gtags の
// ように 1 回ごとにプロセスを起こさない（Windows では 1 回で数十〜百 ms かかり、
// 呼び出し元の名前ごとに引くと秒単位になる）。
func (e *Engine) indexDefs(ctx context.Context, name string) []search.DefHit {
	// ctags の索引があれば gtags には引き直さない。関数とマクロで gtags だけが見つけるものは
	// 測った範囲で無く、ctags に無い名前（__builtin_expect など）で毎回プロセスを起こすだけになる
	if search.CtagsIndexed(e.Root) {
		hits, _ := search.CtagsFindDefinitions(name, e.Root)
		hits = dropMacroMade(name, e.dropMisreads(name, dropHidden(e, hits)))
		if !hasFunc(hits) {
			hits = append(hits, e.misreadDefs(name)...)
		}
		return hits
	}
	if search.GtagsInPath() && search.GtagsIndexed(e.Root) {
		hits, _ := search.GtagsFindDefinitions(ctx, name, e.Root)
		return dropMacroMade(name, e.dropMisreads(name, hits))
	}
	return nil
}

// macroMade は、関数形のマクロ name を呼んで関数を書いた行（openssl の
// `DEFINE_RUN_ONCE_STATIC(ossl_init_base) {`、Linux の `SYSCALL_DEFINE3(read, ...) {`）か。
// 索引はそれを name の関数の定義として載せるが、name は関数ではない。行の頭が name で、
// 前に戻り値の型が無いものだけを数える（name が #define のときに限って使う）。
func macroMade(name string, h search.DefHit) bool {
	if h.Kind != "func" {
		return false
	}
	t := strings.TrimSpace(h.Text)
	if !strings.HasPrefix(t, name) || !strings.HasPrefix(strings.TrimLeft(t[len(name):], " \t"), "(") {
		return false
	}
	// 同じ名前の関数形のマクロがあっても、GNU 流の本当の定義（`int` の次の行の
	// `putchar(int c)`）はマクロで書いた関数ではない: 括弧の中が引数の宣言か、前の行が
	// 戻り値の型
	args := strings.TrimLeft(t[len(name):], " \t")
	if end := strings.LastIndex(args, ")"); end > 0 && allParamDecls(args[1:end]) {
		return false
	}
	if lines, err := search.CachedLines(h.File); err == nil && h.Line >= 2 && h.Line <= len(lines) {
		prev := strings.TrimSpace(lines[h.Line-2])
		if prev != "" && !strings.HasPrefix(prev, "#") && !strings.HasPrefix(prev, "/") && !strings.HasPrefix(prev, "*") &&
			!strings.HasSuffix(prev, ";") && !strings.HasSuffix(prev, "}") && !strings.HasSuffix(prev, "{") &&
			!strings.HasSuffix(prev, ")") && !strings.HasSuffix(prev, "\\") && !strings.HasSuffix(prev, ",") {
			return false
		}
	}
	return true
}

// allParamDecls は、括弧の中の , で区切った全部が引数の宣言（`int c`、`void`、`...`）か。
// マクロの引数（`SYSCALL_DEFINE3(read, unsigned int, fd, ...)` の read や fd）が混ざれば偽。
func allParamDecls(inner string) bool {
	parts := strings.Split(inner, ",")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "..." || (len(parts) == 1 && (p == "" || p == "void")) {
			continue
		}
		if !search.LooksLikeParams(p) {
			return false
		}
	}
	return true
}

var reFuncLikeDefine = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_]\w*)\(`)

// funcLikeDefine は hits に name の関数形の #define があるか。
func funcLikeDefine(name string, hits []search.DefHit) (search.DefHit, bool) {
	for _, h := range hits {
		if m := reFuncLikeDefine.FindStringSubmatch(h.Text); h.Kind == "define" && m != nil && m[1] == name {
			return h, true
		}
	}
	return search.DefHit{}, false
}

// dropMacroMade は、name が関数形のマクロなら、それを呼んで書いた関数の行を定義から外す。
// リンケージの判定（どの定義に届くか）にこれを入れると、マクロを使う所が「32 個の定義の
// どれか」に届くことになる。
func dropMacroMade(name string, hits []search.DefHit) []search.DefHit {
	if _, ok := funcLikeDefine(name, hits); !ok {
		return hits
	}
	out := hits[:0:0]
	for _, h := range hits {
		if !macroMade(name, h) {
			out = append(out, h)
		}
	}
	return out
}

func hasFunc(hits []search.DefHit) bool {
	for _, h := range hits {
		if h.Kind == "func" {
			return true
		}
	}
	return false
}

// dropMisreads は name の関数の定義とされたヒットのうち、`name(...)` を戻り値の型に書いた
// 別の関数の定義（`STACK_OF(X509) *f(...)`）を外す。索引はそれを name の定義として載せる。
func (e *Engine) dropMisreads(name string, hits []search.DefHit) []search.DefHit {
	out := hits[:0:0]
	for _, h := range hits {
		// `#undef putchar` の行を関数の定義として返す索引がある。# の行は関数の定義ではない
		if h.Kind == "func" && strings.HasPrefix(strings.TrimSpace(h.Text), "#") {
			continue
		}
		if h.Kind == "func" {
			abs := e.Abs(h.File)
			next := func() string {
				if ls, err := search.CachedLines(abs); err == nil && h.Line >= 1 && h.Line < len(ls) {
					return ls[h.Line]
				}
				return ""
			}
			if _, ok := search.MacroMisread(name, h.Text, next); ok {
				continue
			}
		}
		out = append(out, h)
	}
	return out
}

// misreadDefs は、索引がマクロの名前の関数として載せたせいで名前では引けない、name の
// 本当の定義を返す（ctags の索引から作る表。gtags だけのツリーでは引けない）。
func (e *Engine) misreadDefs(name string) []search.DefHit {
	if !search.CtagsIndexed(e.Root) {
		return nil
	}
	return dropHidden(e, search.CtagsMisreads(e.Root, name, macroWaitBudget))
}

// dropHidden は隠しフォルダ（.history、.git など）の中の定義を外す。gtags は元から
// それを入れないが、前の版で作った ctags の索引には入っていることがある。
func dropHidden(e *Engine, hits []search.DefHit) []search.DefHit {
	out := hits[:0:0]
	for _, h := range hits {
		hidden := false
		for _, part := range strings.Split(e.Rel(e.Abs(h.File)), "/") {
			if strings.HasPrefix(part, ".") && part != "." && part != ".." {
				hidden = true
				break
			}
		}
		if !hidden {
			out = append(out, h)
		}
	}
	return out
}

// find は file に置かれた定義を返す。file は利用者が書いたもので、末尾が合えばよいが、
// ちょうど同じパスの定義があればそれを選ぶ（lib/x.c と tools/lib/x.c の両方に合うとき）。
func (l *linkage) find(file string) (funcDef, bool) {
	for _, d := range l.defs {
		if exactFile(d.File, file) {
			return d, true
		}
	}
	for _, d := range l.defs {
		if sameFile(d.File, file) {
			return d, true
		}
	}
	return funcDef{}, false
}

// reaches は site（root からの相対）にある呼び出しが、どの定義のファイルに届くかを返す。
// 決められなければ空。
//
// 確かさは問わないので #include は辿らない（呼び出し元の 1 行ごとに引くので、ファイルごとに
// 取り込みの全体を集めると、kmalloc のような名前で数千ファイルぶんになる）。ヘッダーの
// static と外部の定義が両方あれば近さで選ぶ。
func (e *Engine) reaches(ctx context.Context, l *linkage, site string) string {
	var cands []funcDef
	for _, d := range l.defs {
		if d.Static && !isHeader(d.File) {
			if exactFile(site, d.File) {
				return d.File
			}
			continue
		}
		cands = append(cands, d)
	}
	// ソースをソースに取り込む形（unit.go）。同じ翻訳単位のファイルの static に届く
	for _, d := range l.defs {
		if d.Static && !isHeader(d.File) && e.sameUnit(site, d.File) {
			return d.File
		}
	}
	if len(cands) == 0 {
		return ""
	}
	return nearestDef(cands, site)
}

// reachesSure は reaches に、リンケージの規則と取り込みで決まったか（true）、近さで選んだ
// だけか・取り込みが確かめられないか（false）を添える。
func (e *Engine) reachesSure(ctx context.Context, l *linkage, site string) (string, bool) {
	f, sure, _ := e.reachesWhy(ctx, l, site)
	return f, sure
}

// reachesWhy は reachesSure に、確かでないときの理由（利用者に見せる文）を添える。
func (e *Engine) reachesWhy(ctx context.Context, l *linkage, site string) (file string, sure bool, why string) {
	for _, d := range l.defs {
		if d.Static && !isHeader(d.File) && exactFile(site, d.File) {
			return d.File, true, ""
		}
	}
	for _, d := range l.defs {
		if d.Static && !isHeader(d.File) && e.sameUnit(site, d.File) {
			return d.File, true, ""
		}
	}
	var ext, hdr []funcDef
	for _, d := range l.defs {
		switch {
		case !d.Static:
			ext = append(ext, d)
		case isHeader(d.File):
			hdr = append(hdr, d)
		}
	}
	// ヘッダーの static は、呼ぶ側が取り込んでいると見えたものだけを根拠にする。名前が
	// 合うだけのヘッダーを確かな行き先にすると、索引の外のライブラリの同名の関数を呼ぶ所が、
	// 取り込んでもいない static に届くことになる。取り込みの全体は呼ぶ側から前へ辿って
	// 1 回だけ集める（逆向きに、ヘッダーを取り込む側を辿ると fs.h のようなヘッダーで
	// 数十秒かかる）
	if len(hdr) > 0 {
		c := e.includeClosure(ctx, site)
		var sureSeen, maybeSeen []funcDef
		maybeWhy := ""
		for _, d := range hdr {
			switch v, w := c.headerVis(site, d.File); v {
			case visSure:
				sureSeen = append(sureSeen, d)
			case visMaybe:
				maybeSeen = append(maybeSeen, d)
				if maybeWhy == "" {
					maybeWhy = w
				}
			}
		}
		var notes []string
		if len(maybeSeen) > 0 {
			notes = append(notes, "the include of "+maybeSeen[0].File+" is not certain: "+maybeWhy)
		}
		if !c.complete {
			notes = append(notes, "the includes of "+site+" could not all be followed")
		}
		note := strings.Join(notes, "; ")
		switch {
		case len(sureSeen) == 1:
			// 同じ名前のヘッダーの static と外部の定義を両方取り込むとコンパイルできないので、
			// 取り込みが確かに見えた static が 1 つで、ほかに取り込んでいるかもしれないものが
			// 無く、取り込みを全部辿れたときだけ、それに届くと言える
			if note == "" {
				return sureSeen[0].File, true, ""
			}
			return sureSeen[0].File, false, sureSeen[0].File + " is included, but " + note
		case len(sureSeen) > 1:
			return nearestDef(sureSeen, site), false, strconv.Itoa(len(sureSeen)) + " headers included by " + site + " define a static of this name; the one in the nearest directory was assumed"
		case len(maybeSeen) == 1:
			return maybeSeen[0].File, false, note
		case len(maybeSeen) > 1:
			return nearestDef(maybeSeen, site), false, strconv.Itoa(len(maybeSeen)) + " headers that " + site + " may include define a static of this name; the one in the nearest directory was assumed (" + note + ")"
		}
		switch {
		case !c.complete:
			why = "the includes of " + site + " could not all be followed; "
		case c.guessed:
			why = "some includes of " + site + " were resolved by guess among same-named headers; "
		}
	}
	switch {
	case len(ext) == 0 && len(hdr) == 0:
		return "", true, ""
	case len(ext) == 1 && len(hdr) == 0:
		return ext[0].File, true, ""
	case len(ext) == 1:
		// 取り込みの見えないヘッダーの static より、外部リンケージの定義に届くとみるほうが
		// 確からしい。ただ取り込みはマクロやビルドの指定（-include）でも起きるので、確かとはしない
		return ext[0].File, false, why + "the static definitions in headers are not seen to be included by " + site + "; the external definition " + ext[0].File + " was assumed"
	case len(ext) == 0 && len(hdr) == 1:
		return hdr[0].File, false, why + "the only definition is a static in the header " + hdr[0].File + ", which " + site + " is not seen to include (the call may reach a function outside the tree)"
	}
	cands := ext
	if len(cands) == 0 {
		cands = hdr
	}
	return nearestDef(cands, site), false, why + strconv.Itoa(len(cands)) + " definitions of this name; the one in the nearest directory was assumed"
}

// visibility は、ある関数の定義が、ある呼び出しの所から見えるか。
type visibility int8

const (
	visNo    visibility = iota // 見えない（ほかのファイルの static、取り込みの見えないヘッダーの static）
	visMaybe                   // 見えるかもしれないが、確かめられない
	visSure                    // 見える
)

// defVisible は file の line 行にある関数の定義に、site（root からの相対）の呼び出しが
// 届きうるかを、reachesWhy と同じ規則で見る。外部リンケージの定義はどこからでも見える。
// why は visSure でないときの理由（利用者に見せる文）。
//
// 候補が 1 つしか無いことは、届くことの証明にならない。取り込んでいないヘッダーの static は、
// 名前が合うだけで、呼び出しはツリーの外の同名の関数に届くのかもしれない。
func (e *Engine) defVisible(ctx context.Context, file string, line int, site string) (visibility, string) {
	abs := e.Abs(file)
	rel := e.Rel(abs)
	site = filepath.ToSlash(site)
	if !isStaticDef(abs, line) || exactFile(rel, site) {
		return visSure, ""
	}
	if !isHeader(rel) && e.sameUnit(site, rel) {
		return visSure, "" // 取り込みで同じ翻訳単位（unit.go）
	}
	if !isHeader(rel) {
		return visNo, "it is static in " + rel + ", so " + site + " cannot call it (the call may reach a function outside the tree)"
	}
	c := e.includeClosure(ctx, site)
	v, w := c.headerVis(site, rel)
	switch {
	case v == visSure && c.complete:
		return visSure, ""
	case v == visSure:
		return visMaybe, "it is static in the header " + rel + ", which " + site + " includes, but the includes of " + site + " could not all be followed"
	case v == visMaybe:
		return visMaybe, "it is static in the header " + rel + ", and its include is not certain: " + w
	case !c.complete:
		return visMaybe, "it is static in the header " + rel + ", and the includes of " + site + " could not all be followed to see whether it is included"
	case c.guessed:
		// 選ばなかった同じ名前のヘッダー（ほかのアーキテクチャの asm/*.h など）が取り込んで
		// いるのかもしれない
		return visMaybe, "it is static in the header " + rel + ", which " + site + " is not seen to include, but some of its includes were resolved by guess among same-named headers"
	}
	return visNo, "it is static in the header " + rel + ", which " + site + " is not seen to include (the call may reach a function outside the tree)"
}

// nearestDef は defs のうち site に一番近いもののファイル。
func nearestDef(defs []funcDef, site string) string {
	best, score := defs[0].File, -1
	for _, g := range defs {
		if s := rankDef("func", g.File, site); s > score {
			best, score = g.File, s
		}
	}
	return best
}

// includeClosureMax は 1 つのファイルから辿る取り込みの数の上限。越えたら辿りきれなかった
// として、見えた分だけで答える（確かとはしない）。
var includeClosureMax = 4000

// includeClosureTTL は取り込みの集合を使い回す長さの上限。書き換えは印で見つける
// （stampsFresh）ので、これは印に出ない変化（新しく置いたヘッダーで <x.h> の解き方が
// 変わる）を拾い直すためのもの。
const includeClosureTTL = time.Minute

// inclReach は取り込みの閉包の中の 1 つのファイルへの届き方。
type inclReach struct {
	// sure は、条件が真と決まり、推測でもない #include だけを通って届くこと
	sure bool
	// why は sure でないときの理由（通った不確かな取り込みのうち最初のもの）
	why string
}

// inclClosure は 1 つのファイルから #include を直接・間接に辿って届くファイルの集合。
type inclClosure struct {
	files map[string]inclReach // root からの相対 → 届き方
	// complete は、上限や読めないファイルで止めずに全部辿れたこと
	complete bool
	// guessed は、同じ名前のヘッダーが複数あって近さで選んだ取り込みがあったこと。そのときは、
	// 集合に無いことが取り込まないことの証明にならない（選ばなかったほうが取り込むのかもしれない）
	guessed bool
	at      time.Time
	// stamps は辿るときに読んだファイル（読めなかったものも）の、読む前の印。どれかが
	// 変わっていたら使い回さない。起動したままの MCP で #include を消したのに、前の集合で
	// 確かと言い続けないため
	stamps []fileStampAt
}

type fileStampAt struct {
	abs   string
	stamp search.FileStamp
}

// visScope は 1 回の問い合わせの中で、印を確かめた（または作った）閉包の控え。閉包は数百から
// 千を超えるファイルになり、呼び出し先・呼び出し元を 1 つ引くたびに全部を stat すると重い
// （linux の tcp_sendmsg の callees で 1 回 12ms ほど）。問い合わせの途中の書き換えまでは
// 追わず、次の問い合わせで確かめ直す。
type visScope struct {
	checked sync.Map // includeClosure の鍵 → *inclClosure
}

type visScopeKey struct{}

// withVisScope は ctx に問い合わせ 1 回ぶんの visScope を付ける（もう付いていればそのまま）。
func withVisScope(ctx context.Context) context.Context {
	if _, ok := ctx.Value(visScopeKey{}).(*visScope); ok {
		return ctx
	}
	return context.WithValue(ctx, visScopeKey{}, &visScope{})
}

// stampsFresh は、閉包を作るときに読んだファイルがどれも書き換わっていないか。
func (c *inclClosure) stampsFresh() bool {
	for _, s := range c.stamps {
		if search.StatFileStamp(s.abs) != s.stamp {
			return false
		}
	}
	return true
}

// reach は rel への届き方（ファイルの同一性は exactFile の規則で見る）。
func (c *inclClosure) reach(rel string) (inclReach, bool) {
	rel = filepath.ToSlash(rel)
	if r, ok := c.files[rel]; ok {
		return r, true
	}
	for f, r := range c.files {
		if exactFile(f, rel) {
			return r, true
		}
	}
	return inclReach{}, false
}

// headerVis は site が header を取り込むのが見えるか。visMaybe のときは理由を添える。
// 見えないとき（visNo）に、それが取り込まないことの証明になるかは complete と guessed で見る。
func (c *inclClosure) headerVis(site, header string) (visibility, string) {
	if exactFile(site, header) {
		return visSure, ""
	}
	r, ok := c.reach(header)
	switch {
	case !ok:
		return visNo, ""
	case r.sure:
		return visSure, ""
	}
	return visMaybe, r.why
}

// noProfile は設定が渡されないときに #if を評価する設定。名前はどれも分からないままにし、
// 定数で偽と決まる枝（#if 0、ファイルの中で 0 と #define した名前）だけが偽になる。
var noProfile = search.NewProfile()

// includeEdge は閉包の中の #include 1 つ（cur が to を取り込む）。
type includeEdge struct {
	to   string
	sure bool
	why  string
}

// edgeOf は cur（root からの相対）の #include n を、行を囲む #if を p で評価して分ける。
// 全部の行が偽と決まる枝にあれば ok が偽（取り込まない）。真と決まる行があり、推測の
// 解決でもなければ sure。
//
// 取り込みの一覧（includes）は #if を見ずに並べる。それを「確かに見える」根拠にすると、
// #if 0 の中の #include で、取り込んでもいないヘッダーの static を確かな行き先にしてしまう。
// evs は n.Lines の行を評価したもの（評価できなければ nil。分からないとする）。
func edgeOf(cur string, n search.IncludeNode, evs []search.LineEval) (includeEdge, bool) {
	to := filepath.ToSlash(n.ID)
	state := search.TriUnknown
	var names []string
	if len(evs) > 0 {
		state = search.TriFalse
		for _, ev := range evs {
			if ev.State == search.TriTrue {
				state = search.TriTrue
				break
			}
			if ev.State == search.TriUnknown && state == search.TriFalse {
				state, names = search.TriUnknown, ev.Names
			}
		}
	}
	if state == search.TriFalse {
		return includeEdge{}, false
	}
	var whys []string
	if state == search.TriUnknown {
		cond := "a condition that is not known"
		if len(names) > 0 {
			cond += " (" + strings.Join(names, ", ") + ")"
		}
		whys = append(whys, cur+" includes "+to+" only under "+cond)
	}
	if n.Heuristic {
		whys = append(whys, "the include of "+to+" in "+cur+" was resolved by guess among "+strconv.Itoa(len(n.Others)+1)+" headers of that name")
	}
	return includeEdge{to: to, sure: len(whys) == 0, why: strings.Join(whys, "; ")}, true
}

// includeClosure は site（root からの相対）が #include で直接・間接に取り込むファイルの集合を、
// 届き方（確かか、理由）を添えて返す。#if は ctx の設定（無ければ noProfile）で評価し、偽と
// 決まる枝の #include は辿らない。条件が分からない枝と、同じ名前のヘッダーから近さで選んだ
// 取り込みは辿るが、そこから先は確かとしない。#include MACRO のように名前の解けないものは
// 数えない。
func (e *Engine) includeClosure(ctx context.Context, site string) *inclClosure {
	site = filepath.ToSlash(site)
	p := e.ActiveProfile(ctx)
	if p == nil {
		p = noProfile
	}
	key := site + "\x00" + p.Key()
	// 索引の世代が変われば捨てる（derivedGen）。同じ世代でも、読んだファイルの印が
	// 変わっていれば作り直す
	g := e.derivedGen()
	sc, _ := ctx.Value(visScopeKey{}).(*visScope)
	if sc != nil {
		if v, ok := sc.checked.Load(key); ok {
			return v.(*inclClosure)
		}
	}
	fresh := func() *inclClosure {
		if v, ok := e.inclClosures.Load(key); ok {
			if c := v.(*inclClosure); time.Since(c.at) < includeClosureTTL && c.stampsFresh() {
				if sc != nil {
					sc.checked.Store(key, c)
				}
				return c
			}
		}
		return nil
	}
	if c := fresh(); c != nil {
		return c
	}
	mu, _ := e.inclBuilding.LoadOrStore(key, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	// 待っている間にほかの呼び出しが作っていれば、それを使う
	if c := fresh(); c != nil {
		return c
	}
	c := &inclClosure{files: map[string]inclReach{}, complete: true, at: time.Now()}
	adj := map[string][]includeEdge{}
	order := []string{site} // 見つけた順（幅優先）
	queue := []string{site}
	seen := map[string]bool{site: true}
	for len(queue) > 0 {
		if ctx.Err() != nil || len(seen) > includeClosureMax {
			c.complete = false
			break
		}
		cur := queue[0]
		queue = queue[1:]
		abs := e.Abs(cur)
		// 印は読む前に取る（読んでいる間に書き換わったら、次に作り直す）
		c.stamps = append(c.stamps, fileStampAt{abs: abs, stamp: search.StatFileStamp(abs)})
		nodes, err := search.GetFileIncludes(abs, e.Root)
		if err != nil {
			if cur == site {
				c.complete = false
			}
			continue
		}
		// #if の評価はファイルごとに 1 回だけ引く（取り込みごとに引くと、そのたびに stat する）
		var lines []int
		for _, n := range nodes {
			lines = append(lines, n.Lines...)
		}
		var evs []search.LineEval
		if len(lines) > 0 {
			evs, _ = p.EvalLines(abs, lines)
		}
		k := 0
		for _, n := range nodes {
			var nev []search.LineEval
			if len(evs) == len(lines) {
				nev = evs[k : k+len(n.Lines)]
			}
			k += len(n.Lines)
			ed, ok := edgeOf(cur, n, nev)
			if !ok {
				continue
			}
			c.guessed = c.guessed || n.Heuristic
			adj[cur] = append(adj[cur], ed)
			if !seen[ed.to] {
				seen[ed.to] = true
				queue = append(queue, ed.to)
				order = append(order, ed.to)
			}
		}
	}
	// 確かな取り込みだけで届くものを先に決める
	sureQ := []string{site}
	for len(sureQ) > 0 {
		cur := sureQ[0]
		sureQ = sureQ[1:]
		for _, ed := range adj[cur] {
			if _, ok := c.files[ed.to]; ok || !ed.sure || ed.to == site {
				continue
			}
			c.files[ed.to] = inclReach{sure: true}
			sureQ = append(sureQ, ed.to)
		}
	}
	// 残りは、見つけた順に、最初に通った不確かな取り込みを理由にする
	for _, cur := range order {
		from := c.files[cur] // site は空（確か）
		for _, ed := range adj[cur] {
			if _, ok := c.files[ed.to]; ok || ed.to == site {
				continue
			}
			why := ed.why
			if ed.sure {
				why = from.why
			}
			c.files[ed.to] = inclReach{why: why}
		}
	}
	if sc != nil {
		sc.checked.Store(key, c)
	}
	if ctx.Err() == nil {
		// 古い閉包を置き換える（storeDerived の LoadOrStore では、印の変わった古いものが残る）。
		// 作っている間に索引の世代が変わっていたら控えない
		e.cacheMu.RLock()
		if e.cacheGen.Load() == g {
			e.inclClosures.Store(key, c)
		}
		e.cacheMu.RUnlock()
	}
	return c
}

// visibleSites は sites のうち、defFile にある name の定義に届くものだけを残す。
// defFile が空なら、定義が1つのときはそれとみなし、複数なら絞らない。
// 第2戻り値は外した件数。
func (e *Engine) visibleSites(ctx context.Context, name, defFile string, sites []search.CallSite) ([]search.CallSite, int) {
	l := e.linkageOf(ctx, name)
	if len(l.defs) == 0 {
		return sites, 0
	}
	if defFile == "" {
		if len(l.defs) != 1 {
			return sites, 0
		}
		defFile = l.defs[0].File
	}
	target, ok := l.find(defFile)
	if !ok {
		return sites, 0
	}
	// 外部リンケージの定義がこれ1つで、同名の static もヘッダーの定義も無ければ、全部ここに届く
	if !target.Static && len(l.defs) == 1 {
		return sites, 0
	}
	out := sites[:0:0]
	dropped := 0
	for _, s := range sites {
		if exactFile(e.reaches(ctx, l, e.Rel(s.File)), target.File) {
			out = append(out, s)
		} else {
			dropped++
		}
	}
	return out, dropped
}

// sourceGlob は C/C++ のソースとヘッダー（search.SourceGlob）。
const sourceGlob = search.SourceGlob

// reMacroCallEnd は行の終わりが大文字の名前のマクロの呼び出しで閉じていること。
var reMacroCallEnd = regexp.MustCompile(`\b[A-Z_][A-Z0-9_]*\s*\([^()]*\)\s*$`)

// macroCallAbove は line 行（1 始まり）から上へ、空の行を飛ばして最初の行が、; の無い
// マクロの呼び出しで終わる行（`static DEF_SCSI_QCMD(f)`）か。
func macroCallAbove(lines []string, line int) bool {
	for i := line; i >= 1 && i > line-3; i-- {
		t := strings.TrimSpace(stripLineComments(lines[i-1]))
		if t == "" {
			continue
		}
		return reMacroCallEnd.MatchString(t)
	}
	return false
}
