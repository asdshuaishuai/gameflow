// Package acpclient 是 GameFlow 上层唯一可见的 agent 接入点。
//
// 依赖方向（docs/02 §3.1）：
//
//	工作流 / UI  →  internal/acpclient（本包，只暴露领域类型）
//	                        ↓
//	              internal/acpclient/agent → protocol/v1 → transport
//	                        ↓
//	              github.com/coder/acp-go-sdk（禁止外泄）
//
// 任何上层包如果 import 了 coder/acp-go-sdk，都视为架构违规（M0 起用 CI grep 守卫）。
package acpclient

import (
	"context"

	"gameflow/internal/acpclient/agent"
	"gameflow/internal/acpclient/domain"
)

// —— 领域类型别名：上层只写 acpclient.Xxx ——

type (
	AgentInfo          = domain.AgentInfo
	AuthMethodInfo     = domain.AuthMethodInfo
	AgentCapabilities  = domain.AgentCapabilities
	EventType          = domain.EventType
	Money              = domain.Money
	PlanEntry          = domain.PlanEntry
	ToolCallSnapshot   = domain.ToolCallSnapshot
	PermissionOption   = domain.PermissionOption
	PermissionRequest  = domain.PermissionRequest
	ConfigOption       = domain.ConfigOption
	AgentEvent         = domain.AgentEvent
	AcpError           = domain.AcpError
	TurnResult         = domain.TurnResult
	TokenUsage         = domain.TokenUsage
	OpenSessionInput   = domain.OpenSessionInput
	ResumeSessionInput = domain.ResumeSessionInput
	MCPServerConfig    = domain.MCPServerConfig
	PromptBlock        = domain.PromptBlock
	PromptInput        = domain.PromptInput
	ConfigOptionInput  = domain.ConfigOptionInput
	PermissionDecision = domain.PermissionDecision
	PermissionHandler  = domain.PermissionHandler
	AgentHandle        = domain.AgentHandle
	SessionHandle      = domain.SessionHandle
)

// ErrResumeUnsupported 表示 agent 不支持会话续接（docs/03 §7.3）。
var ErrResumeUnsupported = domain.ErrResumeUnsupported

// 事件类型常量
const (
	EventAgentMessageChunk = domain.EventAgentMessageChunk
	EventAgentThoughtChunk = domain.EventAgentThoughtChunk
	EventToolCall          = domain.EventToolCall
	EventToolCallUpdate    = domain.EventToolCallUpdate
	EventPlan              = domain.EventPlan
	EventUsageUpdate       = domain.EventUsageUpdate
	EventNotice            = domain.EventNotice
	EventPermissionRequest = domain.EventPermissionRequest
	// EventTurnEnd 是内部终止事件，Core 用它来有序地发 agent.turn。
	EventTurnEnd = domain.EventTurnEnd
)

// 停止原因（与 ACP v1 对齐）
const (
	StopEndTurn         = "end_turn"
	StopCancelled       = "cancelled"
	StopMaxTokens       = "max_tokens"
	StopMaxTurnRequests = "max_turn_requests"
	StopRefusal         = "refusal"
	StopError           = "error"
)

// Config 是 agent 启动配置。
type Config = agent.Config

// NewAgent 拉起一个 agent 进程并完成 initialize 握手。
// 返回的 handle 满足 AgentHandle；调用方负责 Close。
func NewAgent(ctx context.Context, cfg Config) (AgentHandle, error) {
	return agent.New(ctx, cfg)
}
