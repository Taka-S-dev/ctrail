package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// writingTools はファイルを書くツール。index は GTAGS/tags と参照マップの保存を書く。
// 同じ入力なら同じものを書き直すだけで、ソースには触れない（破壊的ではなく、冪等）。
// ここに無いツールはすべて読むだけ（structure は作られた地図を読むだけ）。
var writingTools = map[string]bool{"index": true}

// toolAnnotations はツールの性質の印。クライアントはこれを見て、読むだけの
// ツールを確認なしで通したり並べて呼んだりする。どのツールもツリーの外
// （ネットワークなど）には出ない。
func toolAnnotations(name string) *mcp.ToolAnnotations {
	f := false
	if !writingTools[name] {
		// destructiveHint と idempotentHint は書くツールにだけ意味がある（MCP の決まり）。
		// 一覧は毎回の会話に載るので、意味の無い印は付けない
		return &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &f}
	}
	return &mcp.ToolAnnotations{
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
