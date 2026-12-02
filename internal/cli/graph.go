package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/render"
)

// graphFlag は答えをグラフの記述で出す --format を足す（loc: 飛び先の一覧も選べる）。
func (c *call) graphFlag() *string {
	return c.choiceFlag("format", "", "print the answer as a graph: "+strings.Join(render.GraphFormats, " or ")+", or loc: one FILE:LINE:COL: text line per row, a jump list an editor can load (default: text)", false, append([]string{"text", "loc"}, render.GraphFormats...)...)
}

// locFlag は、一覧を返すコマンドに --format loc を足す。
func (c *call) locFlag() *string {
	// 値は先に確かめる（答えを探した後で断ると、待った時間が無駄になる）
	return c.choiceFlag("format", "", "loc: print one FILE:LINE:COL: text line per row, a jump list an editor can load (default: text)", false, "text", "loc")
}

// emitList は format が空なら emit と同じ。loc なら飛び先の一覧を出す。
func (c *call) emitList(format string, v any, text func() string) error {
	switch format {
	case "", "text":
		return c.emit(v, text)
	case "loc":
		return c.emitLoc(v, text)
	}
	return errors.New("--format must be loc (or omitted for text), not " + format)
}

// emitLoc は答えを "FILE:LINE:COL: text" の行にして出す。最初の行は、相対パスを読む
// ためのルート（# で始まる注釈の行）。列は、聞いた名前が行の中で最初に出る所。
// 利用者が --max-chars を決めたときだけ切る（エディタに渡す一覧は全部が要る）。
func (c *call) emitLoc(v any, text func() string) error {
	if *c.asJSON {
		return errors.New("--format and --json do not go together: pick one")
	}
	w := c.indexWarning(v)
	c.warned = c.warned || w != ""
	root := ""
	if c.eng != nil {
		root = c.eng.Root
	}
	word := ""
	if len(c.pos) > 0 {
		word = locWord(c.pos[0])
	}
	cols := newColFinder(root, word)
	out := "# root: " + filepath.ToSlash(root) + "\n" + render.Locations(text(), cols.col)
	if w != "" {
		out += "# " + strings.ReplaceAll(strings.TrimRight(w, "\n"), "\n", "\n# ") + "\n"
	}
	if !c.implicitMax && *c.maxChars > 0 {
		out = render.FitAdvice(out, *c.maxChars, c.cutAdvice())
	}
	_, err := io.WriteString(c.out, out)
	return err
}

// locWord は聞いた名前から、行の中で探す語を取り出す（NAME@FILE、ns::NAME、FILE:LINE）。
func locWord(arg string) string {
	if i := strings.Index(arg, "@"); i > 0 {
		arg = arg[:i]
	}
	if i := strings.LastIndex(arg, "::"); i >= 0 {
		arg = arg[i+2:]
	}
	if _, l, _ := splitLoc(arg); l > 0 {
		return ""
	}
	return arg
}

// colFinder はファイルの行を読んで、語の最初の列を返す（ファイルは 1 度だけ読む）。
type colFinder struct {
	root, word string
	files      map[string][]string
}

func newColFinder(root, word string) *colFinder {
	return &colFinder{root: root, word: word, files: map[string][]string{}}
}

func (f *colFinder) col(file string, line int) int {
	lines, ok := f.files[file]
	if !ok {
		p := file
		if !filepath.IsAbs(p) {
			p = filepath.Join(f.root, file)
		}
		if b, err := os.ReadFile(p); err == nil {
			lines = strings.Split(string(b), "\n")
		}
		f.files[file] = lines
	}
	if line < 1 || line > len(lines) {
		return 1
	}
	l := lines[line-1]
	if f.word != "" {
		if i := strings.Index(l, f.word); i >= 0 {
			return i + 1
		}
	}
	// 語が無ければ、行の最初の空白でない文字
	return len(l) - len(strings.TrimLeft(l, " \t")) + 1
}

// emitGraph は format が空なら emit と同じ。グラフの形式なら graph の記述を出す。
// --max-chars（利用者が決めた上限）があれば、根に近い辺と節点から残して収める（途中の
// 文字で切ると描けない）。パイプの既定の上限では切らない（描く道具へ渡すことが多い）。
func (c *call) emitGraph(format string, v any, text func() string, graph func(string) string) error {
	switch {
	case format == "" || format == "text":
		return c.emit(v, text)
	case format == "loc":
		return c.emitLoc(v, text)
	case !render.IsGraphFormat(format):
		return errors.New("--format must be " + strings.Join(render.GraphFormats, " or ") + " or loc, not " + format)
	case *c.asJSON:
		return errors.New("--format and --json do not go together: pick one")
	}
	c.spin.end()
	// 索引の注意はグラフのコメント行にする（後ろに素の行を足すと描けなくなる）
	w := c.indexWarning(v)
	c.warned = c.warned || w != ""
	g := graph(format)
	if !c.implicitMax && *c.maxChars > 0 {
		wc := render.GraphComment(format, w)
		g = render.ReportLimit(render.FitGraph(g, format, *c.maxChars-utf8.RuneCountInString(wc)), *c.maxChars)
	}
	_, err := io.WriteString(c.out, g+render.GraphComment(format, w))
	return err
}
