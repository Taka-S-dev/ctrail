package cli

import (
	"context"
	"io"
	"os"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/render"
)

// stdin は stack が貼られたバックトレースを読む所（テストで差し替える）。
var stdin io.Reader = os.Stdin

func cmdStack(ctx context.Context, c *call) error {
	order := c.fs.String("order", "", "inner: the list starts at the crashing function (as debuggers print); outer: it starts at the outermost caller (default: inner for backtraces; for a list of names, the order in which more calls connect)")
	format := c.locFlag()
	if err := c.parse(); err != nil {
		return err
	}
	if *order != "" && *order != "inner" && *order != "outer" {
		return usageError("stack [TEXT|NAME...] [--order inner|outer]  (--order takes inner or outer)")
	}
	var text string
	if len(c.pos) == 0 || len(c.pos) == 1 && c.pos[0] == "-" {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		text = string(b)
	} else {
		// 名前を並べて渡したときは 1 つずつの行にする（1 つの引数に貼った複数行はそのまま）
		text = strings.Join(c.pos, "\n")
	}
	if strings.TrimSpace(text) == "" {
		return usageError("stack [TEXT|NAME...] [--order inner|outer]  (paste the backtrace on stdin or as one argument)")
	}
	e, err := c.engine()
	if err != nil {
		return err
	}
	r, err := e.Stack(ctx, engine.StackOptions{Text: text, Order: *order})
	if err != nil {
		return err
	}
	return c.emitList(*format, r, func() string { return render.Stack(r) })
}
