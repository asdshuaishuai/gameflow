// gameflow-tools 是给被驱动的 agent 用的 MCP 工具服务器（docs/02 §3.5）。
//
// 通过 stdio 与 agent 通信；工具只读写项目根下的契约文件，不直接改阶段状态。
//
//	go run ./cmd/gameflow-tools --project .
//
// 在真实集成里，Core 会在 session/new 时把它作为 MCP server 交给 agent
// （stdio: command=gameflow-tools, args=--project <root>）。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gameflow/internal/gate"
	"gameflow/internal/mcpserver"
	"gameflow/internal/projectstore"
)

func main() {
	var project string
	flag.StringVar(&project, "project", ".", "项目根目录")
	flag.Parse()

	if err := run(project); err != nil {
		fmt.Fprintln(os.Stderr, "gameflow-tools:", err)
		os.Exit(1)
	}
}

func run(project string) error {
	store, err := projectstore.Open(project)
	if err != nil {
		return fmt.Errorf("打开项目 %q: %w", project, err)
	}

	tools := &mcpserver.Tools{
		Root:     store.Root(),
		Store:    store,
		Registry: gate.DefaultRegistry(),
	}
	srv := mcpserver.NewServer(tools)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// stdio 传输：stdin 关闭（agent 退出）时 Run 返回。
	return srv.Run(ctx, &mcp.StdioTransport{})
}
