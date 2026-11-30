package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/engine"
	"github.com/Taka-S-dev/ctrail/internal/search"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 進み具合の印を付けて index を呼ぶと、notifications/progress が届き、progress は増え続ける。
func TestIndexSendsProgressNotifications(t *testing.T) {
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	root := t.TempDir()
	for i, body := range []string{"int a(void){return 0;}\n", "int b(void){return a();}\n"} {
		if err := os.WriteFile(filepath.Join(root, string(rune('a'+i))+".c"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := engine.New(root)
	if err != nil {
		t.Fatal(err)
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "ctrail-test"}, nil)
	register(s, e)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []*mcp.ProgressNotificationParams
	c := mcp.NewClient(&mcp.Implementation{Name: "client"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
			mu.Lock()
			got = append(got, r.Params)
			mu.Unlock()
		},
	})
	cs, err := c.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	params := &mcp.CallToolParams{Name: "index", Arguments: map[string]any{"only": "gtags"}}
	params.SetProgressToken("tok-1")
	r, err := cs.CallTool(ctx, params)
	if err != nil || r.IsError {
		t.Fatalf("index: err=%v result=%+v", err, r)
	}
	// 通知は応答と別に届くので、最後の知らせ（done）が来るまで少し待つ
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) > 0 && strings.Contains(got[len(got)-1].Message, "gtags done")
	})
	mu.Lock()
	defer mu.Unlock()
	for i, p := range got {
		if p.ProgressToken != "tok-1" {
			t.Errorf("notification %d: token %v", i, p.ProgressToken)
		}
		if i > 0 && p.Progress <= got[i-1].Progress {
			t.Errorf("progress did not increase: %v then %v", got[i-1].Progress, p.Progress)
		}
	}
	if last := got[len(got)-1].Message; !strings.Contains(last, "2/") {
		t.Errorf("last message %q, want the file count 2/...", last)
	}
}

// 印が無ければ通知を送らない。
func TestIndexWithoutTokenSendsNothing(t *testing.T) {
	if indexProgressNotifier(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}}) != nil {
		t.Fatal("notifier without a progress token")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}
