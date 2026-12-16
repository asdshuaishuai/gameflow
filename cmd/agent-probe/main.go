// agent-probe 用一个真实 ACP agent 做连通性与能力探测（docs/00 §0.7 的
// "接入新 agent 零代码，仅新增配置" 的验证工具）。
//
//	agent-probe --agent "npx -y @agentclientprotocol/claude-agent-acp@0.114.0"
//	agent-probe --agent "claude-code-acp" --prompt "写一个 README" --dir /tmp/x
//
// 它只做三件事：连上、看能力矩阵、（可选）跑一轮 prompt 并打印流式事件。
// 不写任何项目状态——那是 Core 的职责。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"gameflow/internal/acpclient"
)

func main() {
	var (
		agentCmd = flag.String("agent", "", "agent 启动命令（空格分隔，必填）")
		dir      = flag.String("dir", ".", "工作目录（项目根）")
		prompt   = flag.String("prompt", "", "可选：跑一轮 prompt")
		timeout  = flag.Duration("timeout", 300*time.Second, "整体超时")
		allow    = flag.Bool("allow", false, "自动允许权限请求（默认全部拒绝）")
	)
	flag.Parse()

	if *agentCmd == "" {
		fmt.Fprintln(os.Stderr, "用法: agent-probe --agent \"<启动命令>\" [--prompt ...] [--dir ...] [--allow]")
		os.Exit(2)
	}
	argv := strings.Fields(*agentCmd)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, *timeout)
	defer cancelTimeout()

	h, err := acpclient.NewAgent(ctx, acpclient.Config{
		ID:          "probe",
		Command:     argv,
		Dir:         *dir,
		Stderr:      os.Stderr,
		InitTimeout: 120 * time.Second,
		PermissionHandler: func(ctx context.Context, req acpclient.PermissionRequest) (acpclient.PermissionDecision, error) {
			fmt.Printf("\n[permission] %s", req.Title)
			if !*allow {
				fmt.Println(" -> 拒绝（未加 --allow）")
				return acpclient.PermissionDecision{Allowed: false}, nil
			}
			for _, o := range req.Options {
				if o.Kind == "allow_once" || o.Kind == "allow_always" {
					fmt.Println(" -> 允许", o.ID)
					return acpclient.PermissionDecision{Allowed: true, OptionID: o.ID}, nil
				}
			}
			fmt.Println(" -> 拒绝（无可允许选项）")
			return acpclient.PermissionDecision{Allowed: false}, nil
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "连接失败:", err)
		os.Exit(1)
	}
	defer h.Close(context.Background())

	caps := h.Caps()
	fmt.Printf("已连接: %s %s\n", h.Info().Name, h.Info().Version)
	fmt.Printf("能力: image=%v resume=%v load=%v close=%v mcpHttp=%v configOptions=%v\n",
		caps.PromptImage, caps.SessionResume, caps.LoadSession, caps.SessionClose,
		caps.MCPHTTP, caps.SessionConfigOptions)
	if *prompt == "" {
		return
	}

	sess, err := h.OpenSession(ctx, acpclient.OpenSessionInput{Cwd: *dir})
	if err != nil {
		fmt.Fprintln(os.Stderr, "开会话失败:", err)
		os.Exit(1)
	}
	defer sess.Close(context.Background())
	fmt.Printf("会话: %s\n---\n", sess.SessionID())

	go func() {
		for ev := range sess.Events() {
			switch ev.Type {
			case acpclient.EventAgentMessageChunk:
				fmt.Print(ev.Text)
			case acpclient.EventToolCall:
				if ev.ToolCall != nil {
					fmt.Printf("\n[tool] %s (%s)\n", ev.ToolCall.Title, ev.ToolCall.Status)
				}
			case acpclient.EventTurnEnd:
				fmt.Printf("\n---\n[turn] %s\n", ev.StopReason)
			}
		}
	}()

	res, err := sess.Prompt(ctx, acpclient.PromptInput{
		Blocks: []acpclient.PromptBlock{{Kind: "text", Text: *prompt}},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "prompt 失败:", err)
		os.Exit(1)
	}
	if res.Error != nil {
		fmt.Fprintln(os.Stderr, "turn 错误:", res.Error)
	}
	fmt.Printf("stopReason=%s\n", res.StopReason)
}
