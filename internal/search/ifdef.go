package search

import (
	"bufio"
	"bytes"
	"container/list"
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/Taka-S-dev/ctrail/internal/model"
)

// ExtractIfdefStack はファイルの matchLine 行目（1始まり）を囲む
// #ifdef/#ifndef/#if ブロックのスタックを返す。
// 外側のブロックが [0]、最内側が末尾。
func ExtractIfdefStack(filePath string, matchLine int) ([]model.IfdefFrame, error) {
	lines, err := cachedLines(filePath)
	if err != nil {
		return nil, err
	}
	return extractStack(lines, matchLine), nil
}

// extractStack は行スライスとマッチ行番号（1始まり）からスタックを計算する。
func extractStack(lines []string, matchLine int) []model.IfdefFrame {
	var stack []model.IfdefFrame
	// branches は stack の段ごとの、それまでの枝の条件（#if / #elif の、入る条件の形）
	var branches [][]string

	limit := matchLine - 1
	if limit > len(lines) {
		limit = len(lines)
	}

	for i := 0; i < limit; i++ {
		raw := lines[i]
		lineNum := i + 1

		// 継続行（末尾 \）は無視してよい（#ifdef 自体が継続することはほぼない）
		trimmed := strings.TrimSpace(raw)
		if !strings.HasPrefix(trimmed, "#") {
			continue
		}
		// # と directive の間の空白を除去。行の後ろのコメント（`#else /* !CONFIG_A */`、
		// `#ifdef X // for y`）は条件ではない。残すと #else を #else と読めず、#else の側の
		// 行に #if の条件（逆）が付く
		body := strings.TrimSpace(stripDirectiveComment(trimmed[1:]))

		switch {
		case hasWord(body, "ifdef"):
			cond := wordAfter(body, "ifdef")
			stack = append(stack, model.IfdefFrame{
				Line:      lineNum,
				Directive: "ifdef",
				Condition: cond,
				Active:    true,
			})
			branches = append(branches, []string{cond})

		case hasWord(body, "ifndef"):
			cond := wordAfter(body, "ifndef")
			stack = append(stack, model.IfdefFrame{
				Line:      lineNum,
				Directive: "ifndef",
				Condition: cond,
				Active:    true,
			})
			branches = append(branches, []string{"!" + cond})

		case hasWord(body, "if") && !hasWord(body, "ifdef") && !hasWord(body, "ifndef"):
			cond := wordAfter(body, "if")
			stack = append(stack, model.IfdefFrame{
				Line:      lineNum,
				Directive: "if",
				Condition: cond,
				Active:    true,
			})
			branches = append(branches, []string{cond})

		case hasWord(body, "elif"):
			cond := wordAfter(body, "elif")
			if len(stack) > 0 {
				stack[len(stack)-1] = model.IfdefFrame{
					Line:      lineNum,
					Directive: "elif",
					Condition: cond,
					Active:    true,
				}
				branches[len(branches)-1] = append(branches[len(branches)-1], cond)
			}

		case body == "else":
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				stack[len(stack)-1] = model.IfdefFrame{
					Line:      lineNum,
					Directive: "else",
					Condition: top.Condition,
					Active:    !top.Active,
					Taken:     elseTaken(branches[len(branches)-1]),
				}
			}

		case hasWord(body, "endif"):
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
				branches = branches[:len(branches)-1]
			}
		}
	}

	return stack
}

// elseTaken は #else の枝に入る条件: それまでの枝の条件をすべて否定して && でつなぐ。
func elseTaken(prev []string) string {
	var parts []string
	for _, c := range prev {
		parts = append(parts, NegateCond(c))
	}
	return strings.Join(parts, " && ")
}

var (
	reCondIdent   = regexp.MustCompile(`^[A-Za-z_]\w*$`)
	reCondDefined = regexp.MustCompile(`^defined\s*(?:\(\s*[A-Za-z_]\w*\s*\)|\s[A-Za-z_]\w*)$`)
)

// NegateCond は #if の条件（X、!X、defined(X)、式）を否定した形にする。
func NegateCond(c string) string {
	c = strings.Join(strings.Fields(c), " ")
	if rest, ok := strings.CutPrefix(c, "!"); ok {
		rest = strings.TrimSpace(rest)
		if reCondIdent.MatchString(rest) || reCondDefined.MatchString(rest) {
			return rest
		}
	}
	if reCondIdent.MatchString(c) || reCondDefined.MatchString(c) {
		return "!" + c
	}
	return "!(" + c + ")"
}

// hasWord は body が指定 word で始まるかチェック（空白または行末が続く）。
func hasWord(body, word string) bool {
	if body == word {
		return true
	}
	if strings.HasPrefix(body, word) {
		next := body[len(word)]
		// `#if(X)`、`#if!defined(X)` のように空白を置かない書き方もある
		return next == ' ' || next == '\t' || next == '(' || next == '!'
	}
	return false
}

// wordAfter は "word rest" から rest を返す。
func wordAfter(body, word string) string {
	if body == word {
		return ""
	}
	return strings.TrimSpace(body[len(word):])
}

// stripDirectiveComment は指示の行からコメントを落とす（閉じない /* は行末まで）。
func stripDirectiveComment(body string) string {
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if strings.HasPrefix(body[i:], "//") {
			break
		}
		if strings.HasPrefix(body[i:], "/*") {
			end := strings.Index(body[i+2:], "*/")
			if end < 0 {
				break
			}
			b.WriteByte(' ')
			i += end + 3
			continue
		}
		b.WriteByte(body[i])
	}
	return b.String()
}

// --- ファイルキャッシュ (LRU, バイト予算制) ---
//
// callers / impact / path は 1 クエリで数十〜数百ファイルを読むため、
// 件数上限だと 1 クエリでキャッシュが一周して以降も毎回ディスクに戻ってしまう。
// 合計バイトで管理し、典型的な C ファイル（数十KB）なら数千件保持できるようにする。

const fileCacheBudgetBytes = 64 * 1024 * 1024 // キャッシュ全体の予算
const fileCacheMaxFileBytes = 8 * 1024 * 1024 // これを超える単一ファイルはキャッシュしない（予算の独占防止）

type cacheEntry struct {
	path  string
	lines []string
	stamp fileStamp // 読んだときのファイルの印（大きさ・更新時刻・同一性）
	bytes int
	elem  *list.Element
}

var fileCache = &lruFileCache{
	budget: fileCacheBudgetBytes,
	items:  make(map[string]*cacheEntry, 256),
}

type lruFileCache struct {
	mu     sync.Mutex
	budget int
	total  int // 保持中エントリの合計バイト
	items  map[string]*cacheEntry
	order  list.List // front = most recently used
}

func (c *lruFileCache) clear() {
	c.mu.Lock()
	c.items = make(map[string]*cacheEntry, 256)
	c.order.Init()
	c.total = 0
	c.mu.Unlock()
}

// 更新時刻だけで照らすと、時刻を保ったままの複写や復元（cp -p、git の一部の操作、
// 時刻の粒度の粗いファイルシステム）で中身が変わっても古い行を返す。大きさと
// ファイルの同一性も見る。同じ時刻・同じ大きさの書き換えまでは見えない。
func (c *lruFileCache) get(path string, stamp fileStamp) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[path]
	if !ok || e.stamp != stamp {
		return nil, false
	}
	c.order.MoveToFront(e.elem)
	return e.lines, true
}

func (c *lruFileCache) put(path string, stamp fileStamp, lines []string, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[path]; ok {
		c.total += size - e.bytes
		e.lines = lines
		e.stamp = stamp
		e.bytes = size
		c.order.MoveToFront(e.elem)
	} else {
		e := &cacheEntry{path: path, lines: lines, stamp: stamp, bytes: size}
		e.elem = c.order.PushFront(e)
		c.items[path] = e
		c.total += size
	}
	for c.total > c.budget {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		oe := oldest.Value.(*cacheEntry)
		c.order.Remove(oldest)
		delete(c.items, oe.path)
		c.total -= oe.bytes
	}
}

// CachedLines はファイルの行スライスをキャッシュ付きで返す。
func CachedLines(path string) ([]string, error) { return cachedLines(path) }

// cachedLinesHook はテストが読んだファイルを数えるための差し込み口（通常は nil）。
var cachedLinesHook func(path string)

func cachedLines(path string) ([]string, error) {
	if cachedLinesHook != nil {
		cachedLinesHook(path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	// 印は読む前に取る。読んでいる間に書き換わったら、控えは古い印のものになり、
	// 次に読み直される
	stamp := stampOf(info)
	if lines, ok := fileCache.get(path, stamp); ok {
		return lines, nil
	}
	lines, err := readLines(path)
	if err != nil {
		return nil, err
	}
	// 大きすぎるファイルはキャッシュしない（メモリ節約）
	totalBytes := 0
	for _, l := range lines {
		totalBytes += len(l) + 1
	}
	if totalBytes <= fileCacheMaxFileBytes {
		fileCache.put(path, stamp, lines, totalBytes)
	}
	return lines, nil
}

func readLines(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	// BOM / エンコーディング判定して UTF-8 に変換
	data := toUTF8(raw)

	var lines []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 512*1024), 512*1024)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	return lines, scanner.Err()
}

// Encoding は DetectEncoding が判定するファイルエンコーディング。
type Encoding int

const (
	EncUTF8 Encoding = iota
	EncUTF8BOM
	EncUTF16LE
	EncUTF16BE
	EncSJIS
	EncEUCJP
	EncUnknown
)

// DetectEncoding はバイト列のエンコーディングを判定する。
// 判定順は toUTF8 の従来挙動と同一 (BOM → UTF-8 → Shift-JIS/EUC-JP)。
//
// Shift-JIS/EUC-JP の判別は「エラーが出ない方を採用」ではできない: x/text の
// 両デコーダは不正バイト列をエラーにせず U+FFFD へ置換するため、err はほぼ
// 常に nil になり、判定順で先に試した方 (SJIS) が実質固定で勝ってしまう
// (EUC-JP ファイルが化けたまま SJIS 判定される)。そこで両方でデコードし、
// 置換文字 (U+FFFD) の出現数が少ない方を採用する。同数なら従来通り SJIS を
// 優先。両方とも置換だらけなら日本語エンコーディングではないとみなす。
func DetectEncoding(b []byte) Encoding {
	if bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) {
		return EncUTF8BOM
	}
	if bytes.HasPrefix(b, []byte{0xFF, 0xFE}) {
		return EncUTF16LE
	}
	if bytes.HasPrefix(b, []byte{0xFE, 0xFF}) {
		return EncUTF16BE
	}
	if utf8.Valid(b) {
		return EncUTF8
	}
	if len(b) == 0 {
		return EncUnknown
	}
	sjisOut, _, _ := transform.Bytes(japanese.ShiftJIS.NewDecoder(), b)
	eucOut, _, _ := transform.Bytes(japanese.EUCJP.NewDecoder(), b)
	sjisBad, sjisTotal := countReplacementRunes(sjisOut)
	eucBad, eucTotal := countReplacementRunes(eucOut)
	// 半分以上が置換文字なら、どちらのデコード結果ももはや妥当な日本語テキス
	// トとは言えない。
	if sjisTotal > 0 && eucTotal > 0 && sjisBad*2 > sjisTotal && eucBad*2 > eucTotal {
		return EncUnknown
	}
	if eucBad < sjisBad {
		return EncEUCJP
	}
	return EncSJIS
}

// countReplacementRunes はデコード結果に含まれる U+FFFD (置換文字) の数と
// 総 rune 数を返す。
func countReplacementRunes(b []byte) (bad, total int) {
	for _, r := range string(b) {
		total++
		if r == utf8.RuneError {
			bad++
		}
	}
	return bad, total
}

// DecodeText は道具の出力など、符号化の分からない文を UTF-8 にする（Windows の日本語の
// 道具は Shift-JIS で書く。そのまま出すと文字化けする）。
func DecodeText(b []byte) string { return string(toUTF8(b)) }

// toUTF8 はバイト列のエンコーディングを判定して UTF-8 に変換する。
// 対応: UTF-8 BOM, UTF-16 LE/BE BOM, Shift-JIS, EUC-JP。
// UTF-8 の行が混ざる Shift-JIS / EUC-JP のファイルは行ごとに読む。
func toUTF8(b []byte) []byte {
	enc := DetectEncoding(b)
	if enc == EncSJIS || enc == EncEUCJP || enc == EncUnknown {
		if out, ok := mixedToUTF8(b); ok {
			return out
		}
	}
	return decodeAs(b, enc)
}

// mixedToUTF8 は UTF-8 の行とそうでない行が混ざったバイト列を、行ごとに読んで UTF-8 にする。
// UTF-8 と言い切れる行が無ければ false（全体を 1 つの符号化で読む）。
// Shift-JIS と EUC-JP の 2 バイト目に改行は現れないので、先に行で切ってよい。
func mixedToUTF8(b []byte) ([]byte, bool) {
	lines := bytes.SplitAfter(b, []byte{'\n'})
	kinds := make([]lineKind, len(lines))
	var utf, legacy int
	for i, l := range lines {
		kinds[i] = classifyLine(l)
		switch kinds[i] {
		case lineUTF8:
			utf++
		case lineLegacy:
			legacy++
		}
	}
	if utf == 0 {
		return nil, false
	}
	isLegacy := func(k lineKind) bool {
		return k == lineLegacy || k == lineEither && legacy > utf
	}
	// Shift-JIS か EUC-JP かは、UTF-8 の行を除いた残りだけで決める
	var rest []byte
	for i, l := range lines {
		if isLegacy(kinds[i]) {
			rest = append(rest, l...)
		}
	}
	enc := DetectEncoding(rest)
	out := make([]byte, 0, len(b)+len(b)/2)
	for i, l := range lines {
		if isLegacy(kinds[i]) {
			l = decodeAs(l, enc)
		}
		out = append(out, l...)
	}
	return out, true
}

type lineKind int

const (
	lineASCII  lineKind = iota
	lineUTF8            // UTF-8 と言い切れる
	lineLegacy          // UTF-8 としては読めない
	lineEither          // UTF-8 としても読めるが、半角カナなどの並びかもしれない
)

// classifyLine は 1 行が UTF-8 かを見る。証拠にするのは 3 バイト以上の文字だけ: 2 バイトの
// 文字は Shift-JIS の半角カナや EUC-JP の漢字の並びと区別できない。途中で切れた文字が
// あっても、読めた文字のほうが多ければ UTF-8 とする。ただし Shift-JIS か EUC-JP として
// きれいに読める行はそちら: Shift-JIS の「宣言」は UTF-8 の 1 文字と余りにも見える。
func classifyLine(line []byte) lineKind {
	l := line
	var long, short, bad int // それぞれのバイト数
	for len(l) > 0 {
		r, n := utf8.DecodeRune(l)
		switch {
		case r == utf8.RuneError && n == 1:
			bad++
		case n >= 3:
			long += n
		case n == 2:
			short += n
		}
		l = l[n:]
	}
	switch {
	case long > bad && (bad == 0 || !readsAsLegacy(line)):
		return lineUTF8
	case bad > 0:
		return lineLegacy
	case short > 0:
		return lineEither
	}
	return lineASCII
}

// readsAsLegacy は b が Shift-JIS か EUC-JP として置換文字なしに読めるか。
func readsAsLegacy(b []byte) bool {
	for _, enc := range []Encoding{EncSJIS, EncEUCJP} {
		if bad, _ := countReplacementRunes(decodeAs(b, enc)); bad == 0 {
			return true
		}
	}
	return false
}

// decodeAs は enc で書かれたバイト列を UTF-8 にする。読めなければそのまま返す。
func decodeAs(b []byte, enc Encoding) []byte {
	switch enc {
	case EncUTF8BOM:
		return b[3:]
	case EncUTF16LE:
		if out, _, err := transform.Bytes(unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder(), b); err == nil {
			return out
		}
		// If UTF-16 decode fails, fall through to return b.
		// Bytes starting with 0xFF/0xFE are invalid in UTF-8, SJIS, and EUC-JP,
		// so returning unchanged is equivalent to the old inline try-all-encodings path.
	case EncUTF16BE:
		if out, _, err := transform.Bytes(unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder(), b); err == nil {
			return out
		}
		// Same reasoning as UTF-16 LE above.
	case EncSJIS:
		if out, _, err := transform.Bytes(japanese.ShiftJIS.NewDecoder(), b); err == nil {
			return out
		}
	case EncEUCJP:
		if out, _, err := transform.Bytes(japanese.EUCJP.NewDecoder(), b); err == nil {
			return out
		}
	}
	return b
}
