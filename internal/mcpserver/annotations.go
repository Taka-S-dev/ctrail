package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// writingTools は索引の外にファイルを書くツール。index は GTAGS/tags を、
// structure は build のときに参照マップの保存を書く。どちらも同じ入力なら同じ
// ものを書き直すだけで、ソースには触れない（破壊的ではなく、冪等）。
// ここに無いツールはすべて読むだけ。
var writingTools = map[string]bool{"index": true, "structure": true}

// toolAnnotations はツールの性質の印。クライアントはこれを見て、読むだけの
// ツールを確認なしで通したり並べて呼んだりする。どのツールもツリーの外
// （ネットワークなど）には出ない。
func toolAnnotations(name string) *mcp.ToolAnnotations {
	f := false
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    !writingTools[name],
		DestructiveHint: &f,
		IdempotentHint:  true,
		OpenWorldHint:   &f,
	}
}

// annotateTools は tools/list の答えの各ツールに印を付ける。印は名前の表から
// 決めるので、ツールを登録する行ごとに書かずに済み、付け忘れも起きない。
// 登録済みの Tool は書き換えず、写しに付けて返す（一覧は並行して読まれる）。
func annotateTools(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		if err != nil || method != "tools/list" {
			return res, err
		}
		lr, ok := res.(*mcp.ListToolsResult)
		if !ok {
			return res, err
		}
		tools := make([]*mcp.Tool, len(lr.Tools))
		for i, t := range lr.Tools {
			c := *t
			if c.Annotations == nil {
				c.Annotations = toolAnnotations(c.Name)
			}
			tools[i] = &c
		}
		cp := *lr
		cp.Tools = tools
		return &cp, nil
	}
}
