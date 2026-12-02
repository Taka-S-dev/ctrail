package mcpserver

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 読むだけのツールには readOnly を、索引や参照マップを書くツール（index）には
// 書く（ただし壊さず冪等）印を付ける。structure は地図を読むだけ。全ツールに付いていることも確かめる。
func TestToolAnnotations(t *testing.T) {
	cs, _ := connect(t)
	res, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) < 10 {
		t.Fatalf("only %d tools listed", len(res.Tools))
	}
	for _, tl := range res.Tools {
		a := tl.Annotations
		if a == nil {
			t.Errorf("%s: no annotations", tl.Name)
			continue
		}
		wantRO := tl.Name != "index"
		if a.ReadOnlyHint != wantRO {
			t.Errorf("%s: readOnlyHint = %v, want %v", tl.Name, a.ReadOnlyHint, wantRO)
		}
		if a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: openWorldHint must be false", tl.Name)
		}
		if wantRO {
			// 読むだけのツールには、書くツールにだけ意味のある印を付けない
			if a.DestructiveHint != nil {
				t.Errorf("%s: destructiveHint is set on a read-only tool", tl.Name)
			}
			continue
		}
		if a.DestructiveHint == nil || *a.DestructiveHint {
			t.Errorf("%s: destructiveHint must be false", tl.Name)
		}
		if !a.IdempotentHint {
			t.Errorf("%s: idempotentHint must be true", tl.Name)
		}
	}
}
