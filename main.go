// Command ctrail reads C/C++ code through gtags, ctags and ripgrep, for bug
// hunting and impact analysis. Every question is a subcommand; `ctrail mcp`
// serves the same questions as MCP tools.
package main

import (
	"log/slog"
	"os"

	"github.com/Taka-S-dev/ctrail/internal/cli"
	"github.com/Taka-S-dev/ctrail/internal/mcpserver"
)

func main() {
	// 検索エンジンの進捗ログは標準エラーへ。既定では警告以上だけ
	level := slog.LevelWarn
	if os.Getenv("CTRAIL_DEBUG") != "" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	cli.MCPServe = mcpserver.Serve
	os.Exit(cli.Main(os.Args[1:], os.Stdout, os.Stderr))
}
