package mcpserver

import (
	"context"
	"fmt"
	"time"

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

// heartbeatEvery は長い問い合わせの途中の知らせの間隔。
var heartbeatEvery = 2 * time.Second

// heartbeat は、クライアントが progressToken を付けて呼んだとき、答えが出るまで
// heartbeatEvery ごとに経過の時間を notifications/progress で送る。速く終わる問い合わせは
// 何も送らない。index は自分で進み具合を送るので除く。返す関数で止める。
func heartbeat(ctx context.Context, req *mcp.CallToolRequest, tool string) (stop func()) {
	if tool == "index" || req == nil || req.Params == nil || req.Session == nil {
		return func() {}
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return func() {}
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(finished)
		t := time.NewTicker(heartbeatEvery)
		defer t.Stop()
		seq := 0
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				seq++
				el := time.Since(start).Round(time.Second)
				_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
					ProgressToken: token,
					Progress:      float64(seq),
					Message:       fmt.Sprintf("%s: still working, %s elapsed", tool, el),
				})
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}
