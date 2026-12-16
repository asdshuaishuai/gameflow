package agent

import (
	"context"

	"github.com/coder/acp-go-sdk"

	"gameflow/internal/acpclient/domain"
	v1 "gameflow/internal/acpclient/protocol/v1"
)

// clientImpl 实现 acp.Client。它是协议回调的唯一入口：
// agent 发来的通知/请求在这里被翻译成领域事件，交给对应 session。
//
// 注意：客户端**不声明** fs / terminal 能力（docs/02 §3.3 D3），因此这里对
// 这些方法的实现一律返回 method not found——如果 agent 越界调用，应立刻暴露，
// 而不是被我们悄悄代理。
type clientImpl struct {
	a *Agent
}

func (c *clientImpl) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	s := c.a.session(string(n.SessionId))
	if s == nil {
		// 会话已关闭后仍可能收到尾包；丢弃而不是报错，避免污染 agent 的 turn。
		return nil
	}
	for _, ev := range v1.Events(n) {
		s.emit(ev)
	}
	return nil
}

func (c *clientImpl) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	s := c.a.session(string(p.SessionId))

	req := domain.PermissionRequest{
		ToolCall: domain.ToolCallSnapshot{
			ID: string(p.ToolCall.ToolCallId),
		},
	}
	if v, ok := p.ToolCall.Title.Value(); ok {
		req.Title = v
	}
	if v, ok := p.ToolCall.Kind.Value(); ok {
		req.ToolCall.Kind = string(v)
	}
	if v, ok := p.ToolCall.Status.Value(); ok {
		req.ToolCall.Status = string(v)
	}
	for _, o := range p.Options {
		req.Options = append(req.Options, domain.PermissionOption{
			ID:   string(o.OptionId),
			Name: o.Name,
			Kind: string(o.Kind),
		})
	}

	var cancelCh <-chan struct{}
	if s != nil {
		s.emit(domain.AgentEvent{Type: domain.EventPermissionRequest, PermissionRequest: &req})
		cancelCh = s.cancelSignal()
	}

	decision := c.a.perm.decide(ctx, cancelCh, req)
	if !decision.Allowed || decision.OptionID == "" {
		return acp.RequestPermissionResponse{
			Outcome: acp.RequestPermissionOutcome{
				Cancelled: &acp.RequestPermissionOutcomeCancelled{},
			},
		}, nil
	}
	return acp.RequestPermissionResponse{
		Outcome: acp.RequestPermissionOutcome{
			Selected: &acp.RequestPermissionOutcomeSelected{
				OptionId: acp.PermissionOptionId(decision.OptionID),
			},
		},
	}, nil
}

// —— 以下能力客户端主动不声明，一律 method not found ——

func (c *clientImpl) ReadTextFile(ctx context.Context, p acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, acp.NewMethodNotFound(acp.ClientMethodFsReadTextFile)
}

func (c *clientImpl) WriteTextFile(ctx context.Context, p acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, acp.NewMethodNotFound(acp.ClientMethodFsWriteTextFile)
}

func (c *clientImpl) CreateTerminal(ctx context.Context, p acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalCreate)
}

func (c *clientImpl) KillTerminal(ctx context.Context, p acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalKill)
}

func (c *clientImpl) TerminalOutput(ctx context.Context, p acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalOutput)
}

func (c *clientImpl) ReleaseTerminal(ctx context.Context, p acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalRelease)
}

func (c *clientImpl) WaitForTerminalExit(ctx context.Context, p acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalWaitForExit)
}

func (c *clientImpl) CreateElicitation(ctx context.Context, p acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound(acp.ClientMethodElicitationCreate)
}

func (c *clientImpl) CompleteElicitation(ctx context.Context, p acp.CompleteElicitationNotification) error {
	return acp.NewMethodNotFound(acp.ClientMethodElicitationComplete)
}
