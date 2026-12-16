// mock-acp-agent 是一个可脚本化的 ACP agent，用于在没有任何真实 agent 的情况下
// 测试 GameFlow 的协议层（docs/07 §5 的 M0-D1）。
//
// 用法：
//
//	go run ./cmd/mock-acp-agent --script scenario.json
//
// 不带 --script 时使用内置默认场景。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/acp-go-sdk"
)

type mockAgent struct {
	sc      *Scenario
	conn    *acp.AgentSideConnection
	counter callCounter

	mu        sync.Mutex
	cancelled map[string]*atomic.Bool
}

var _ acp.Agent = (*mockAgent)(nil)

func main() {
	var scriptPath string
	flag.StringVar(&scriptPath, "script", "", "场景 JSON 路径；为空时使用内置默认场景")
	flag.Parse()

	sc, err := loadScenario(scriptPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mock-acp-agent:", err)
		os.Exit(1)
	}

	ag := &mockAgent{
		sc:        sc,
		cancelled: make(map[string]*atomic.Bool),
	}
	asc := acp.NewAgentSideConnection(ag, os.Stdout, os.Stdin)
	ag.conn = asc
	<-asc.Done()
}

// —— ACP Agent 接口实现 ——

func (a *mockAgent) Initialize(ctx context.Context, p acp.InitializeRequest) (acp.InitializeResponse, error) {
	if code, ok := a.sc.Faults.ErrorCodeOn["initialize"]; ok {
		return acp.InitializeResponse{}, acp.NewRequestError(code, "injected fault: initialize", nil)
	}
	caps := acp.AgentCapabilities{
		LoadSession: a.sc.Capabilities.LoadSession,
		McpCapabilities: acp.McpCapabilities{
			Http: a.sc.Capabilities.MCPHTTP,
			Sse:  a.sc.Capabilities.MCPSSE,
		},
		PromptCapabilities: acp.PromptCapabilities{Image: a.sc.Capabilities.Image},
	}
	if a.sc.Capabilities.Resume {
		caps.SessionCapabilities.Resume = &acp.SessionResumeCapabilities{}
	}
	if a.sc.Capabilities.Close {
		caps.SessionCapabilities.Close = &acp.SessionCloseCapabilities{}
	}
	return acp.InitializeResponse{
		ProtocolVersion:   p.ProtocolVersion,
		AgentCapabilities: caps,
		AgentInfo: &acp.Implementation{
			Name:    "mock-acp-agent",
			Version: "0.1.0-m0",
		},
	}, nil
}

func (a *mockAgent) Authenticate(ctx context.Context, p acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}

func (a *mockAgent) Logout(ctx context.Context, p acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (a *mockAgent) NewSession(ctx context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if code, ok := a.sc.Faults.ErrorCodeOn["session/new"]; ok {
		return acp.NewSessionResponse{}, acp.NewRequestError(code, "injected fault: session/new", nil)
	}
	n := a.counter.next("session/new")
	id := fmt.Sprintf("sess_%d", n)
	a.mu.Lock()
	a.cancelled[id] = &atomic.Bool{}
	a.mu.Unlock()
	return acp.NewSessionResponse{SessionId: acp.SessionId(id)}, nil
}

func (a *mockAgent) Prompt(ctx context.Context, p acp.PromptRequest) (acp.PromptResponse, error) {
	n := a.counter.next("session/prompt")
	if crashRequested(a.sc.Faults.CrashOn, "session/prompt", n) {
		fmt.Fprintln(os.Stderr, "mock-acp-agent: injected crash on session/prompt#", n)
		os.Exit(2)
	}
	if code, ok := a.sc.Faults.ErrorCodeOn["session/prompt"]; ok {
		return acp.PromptResponse{}, acp.NewRequestError(code, "injected fault: session/prompt", nil)
	}

	sid := string(p.SessionId)
	script := a.sc.scriptOf("session/prompt", n)
	reason := a.runScript(ctx, sid, script)
	return acp.PromptResponse{StopReason: reason}, nil
}

func (a *mockAgent) Cancel(ctx context.Context, p acp.CancelNotification) error {
	a.mu.Lock()
	if f, ok := a.cancelled[string(p.SessionId)]; ok {
		f.Store(true)
	}
	a.mu.Unlock()
	return nil
}

func (a *mockAgent) CloseSession(ctx context.Context, p acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, nil
}

func (a *mockAgent) DeleteSession(ctx context.Context, p acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}

func (a *mockAgent) ListSessions(ctx context.Context, p acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}

func (a *mockAgent) ResumeSession(ctx context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.ResumeSessionResponse{}, nil
}

func (a *mockAgent) SetSessionConfigOption(ctx context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	return acp.SetSessionConfigOptionResponse{}, nil
}

func (a *mockAgent) SetSessionMode(ctx context.Context, p acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	return acp.SetSessionModeResponse{}, nil
}

// —— 脚本执行 ——

func (a *mockAgent) runScript(ctx context.Context, sid, script string) acp.StopReason {
	cancel := a.cancelFlag(sid)

	for _, raw := range splitCommands(script) {
		if cancel.Load() {
			return acp.StopReasonCancelled
		}
		f := splitFields(raw)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "emit":
			if len(f) < 2 {
				continue
			}
			a.emit(ctx, sid, f[1], f[2:])
		case "permission":
			title := "需要确认"
			if len(f) > 1 {
				title = f[1]
			}
			a.requestPermission(ctx, sid, title)
		case "delay":
			if len(f) < 2 {
				continue
			}
			if !sleepCtx(ctx, parseDelay(f[1]), cancel) {
				return acp.StopReasonCancelled
			}
		case "end_turn":
			return acp.StopReasonEndTurn
		case "refuse":
			return acp.StopReasonRefusal
		case "cancel":
			return acp.StopReasonCancelled
		}
	}
	return acp.StopReasonEndTurn
}

func (a *mockAgent) emit(ctx context.Context, sid, kind string, args []string) {
	text := ""
	if len(args) > 0 {
		text = args[0]
	}
	var u acp.SessionUpdate
	switch kind {
	case "thought":
		u = acp.SessionUpdate{
			AgentThoughtChunk: &acp.SessionUpdateAgentThoughtChunk{Content: textBlock(text)},
		}
	case "message":
		u = acp.SessionUpdate{
			AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: textBlock(text)},
		}
	case "tool_call":
		name := "read"
		if len(args) > 0 {
			name = args[0]
		}
		u = acp.SessionUpdate{
			ToolCall: &acp.SessionUpdateToolCall{
				ToolCallId: acp.ToolCallId("call_" + name),
				Title:      "工具: " + name,
				Status:     acp.ToolCallStatusPending,
			},
		}
	case "plan":
		entries := make([]acp.PlanEntry, 0, len(args))
		for _, s := range args {
			entries = append(entries, acp.PlanEntry{Content: s, Priority: "medium", Status: "pending"})
		}
		u = acp.SessionUpdate{Plan: &acp.SessionUpdatePlan{Entries: entries}}
	default:
		return
	}
	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: acp.SessionId(sid),
		Update:    u,
	})
}

func (a *mockAgent) requestPermission(ctx context.Context, sid, title string) {
	resp, err := a.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
		SessionId: acp.SessionId(sid),
		ToolCall: acp.ToolCallUpdate{
			ToolCallId: acp.ToolCallId("call_perm"),
			Title:      acp.PatchSet(title),
		},
		Options: []acp.PermissionOption{
			{OptionId: "allow-once", Name: "允许一次", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: "reject-once", Name: "拒绝", Kind: acp.PermissionOptionKindRejectOnce},
		},
	})
	if err != nil {
		return
	}
	_ = resp // 裁决结果由客户端决定；脚本不因拒绝而中断，便于测试各分支
}

func (a *mockAgent) cancelFlag(sid string) *atomic.Bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.cancelled[sid]
	if !ok {
		f = &atomic.Bool{}
		a.cancelled[sid] = f
	}
	return f
}

// sleepCtx 睡眠 d，期间若 ctx 结束或会话被取消返回 false。
func sleepCtx(ctx context.Context, d time.Duration, cancel *atomic.Bool) bool {
	if d <= 0 {
		return true
	}
	deadline := time.Now().Add(d)
	tick := 10 * time.Millisecond
	for {
		if cancel.Load() {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(tick):
		}
		if time.Now().After(deadline) {
			return true
		}
	}
}
