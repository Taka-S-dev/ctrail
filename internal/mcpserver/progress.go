package mcpserver

import (
	"context"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/render"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// indexProgressNotifier は、クライアントが進み具合の印（progressToken）を付けて呼んだとき、
// 索引づくりの進み具合を notifications/progress で送る関数を返す。印が無ければ nil。
// 長い索引づくりの間も知らせが届くので、クライアントは止まったと見なさずに待てる。
func indexProgressNotifier(ctx context.Context, req *mcp.CallToolRequest) func(engine.IndexProgress) {
	if req == nil || req.Params == nil || req.Session == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	latest := map[string]engine.IndexProgress{}
	var order []string
	seq := 0
	return func(p engine.IndexProgress) {
		if _, ok := latest[p.Index]; !ok {
			order = append(order, p.Index)
		}
		latest[p.Index] = p
		ps := make([]engine.IndexProgress, 0, len(order))
		for _, k := range order {
			ps = append(ps, latest[k])
		}
		// progress は知らせるたびに増やす決まり。全体の数は索引ごとに違うので送らず、
		// 割合は文に書く
		seq++
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Progress:      float64(seq),
			Message:       render.IndexProgress(ps),
		})
	}
}
