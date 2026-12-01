package cli

import (
	"errors"
	"io"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/render"
)

// graphFlag は答えをグラフの記述で出す --format を足す。
func (c *call) graphFlag() *string {
	return c.fs.String("format", "", "print the answer as a graph: "+strings.Join(render.GraphFormats, " or ")+" (default: text)")
}

// emitGraph は format が空なら emit と同じ。グラフの形式なら graph の記述を出す
// （--max-chars では切らない。途中で切ると描けない）。
func (c *call) emitGraph(format string, v any, text func() string, graph func(string) string) error {
	switch {
	case format == "" || format == "text":
		return c.emit(v, text)
	case !render.IsGraphFormat(format):
		return errors.New("--format must be " + strings.Join(render.GraphFormats, " or ") + ", not " + format)
	case *c.asJSON:
		return errors.New("--format and --json do not go together: pick one")
	}
	// 索引の注意はグラフのコメント行にする（後ろに素の行を足すと描けなくなる）
	w := c.indexWarning(v)
	c.warned = c.warned || w != ""
	_, err := io.WriteString(c.out, graph(format)+render.GraphComment(format, w))
	return err
}
