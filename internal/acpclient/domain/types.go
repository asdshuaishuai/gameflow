// Package domain holds the only types the rest of GameFlow sees.
//
// 铁律（见 docs/02-架构与技术选型.md §3.1）：上层任何 Go 包都不允许 import
// github.com/coder/acp-go-sdk。协议细节只存在于 internal/acpclient 内部，
// 对外只有本包的类型与 export.go 里的别名。
package domain

import (
	"context"
	"errors"
)

// AgentInfo 是 initialize 返回的身份信息。
type AgentInfo struct {
	ID      string `json:"id"`    // GameFlow 侧的稳定标识（来自启动配置）
	Name    string `json:"name"`  // agent 自报名称，如 "claude-agent-acp"
	Title   string `json:"title"` // 可选的展示名
	Version string `json:"version"`
}

// AuthMethodInfo 是一次认证方式（agent 可声明 0..N 种）。
type AuthMethodInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// AgentCapabilities 是能力探测的规范化结果（docs/02 §3.3 D2）。
// UI 只按这些布尔位降级，不读取协议原始字段。
type AgentCapabilities struct {
	PromptImage          bool             `json:"promptImage"`
	LoadSession          bool             `json:"loadSession"`
	MCPHTTP              bool             `json:"mcpHttp"`
	MCPSse               bool             `json:"mcpSse"`
	SessionResume        bool             `json:"sessionResume"`
	SessionClose         bool             `json:"sessionClose"`
	SessionList          bool             `json:"sessionList"`
	SessionDelete        bool             `json:"sessionDelete"`
	SessionSystemPrompt  bool             `json:"sessionSystemPrompt"`
	SessionConfigOptions bool             `json:"sessionConfigOptions"`
	AuthMethods          []AuthMethodInfo `json:"authMethods"`
}

// EventType 是归一化后的 agent 事件类型。取值对应 ACP v1 的 session/update 变体。
type EventType string

const (
	EventAgentMessageChunk EventType = "agent_message_chunk"
	EventAgentThoughtChunk EventType = "agent_thought_chunk"
	EventToolCall          EventType = "tool_call"
	EventToolCallUpdate    EventType = "tool_call_update"
	EventPlan              EventType = "plan"
	EventUsageUpdate       EventType = "usage_update"
	EventNotice            EventType = "notice"
	EventPermissionRequest EventType = "permission_request"
	// EventTurnEnd 是**内部**终止事件：由 Prompt 在返回前投入事件流，
	// 保证"turn 结束"排在所有流式事件之后（UI 不会先看到结束再看到消息）。
	EventTurnEnd EventType = "turn_end"
)

// Money 是费用；金额为 0 时仅表示"未知"。
type Money struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// PlanEntry 是 agent 计划中的一条。
type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

// ToolCallSnapshot 是工具调用的当前快照（tool_call 与 tool_call_update 归一后）。
type ToolCallSnapshot struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

// PermissionOption 是权限卡片上的一个选项。
type PermissionOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"` // allow_once | allow_always | reject_once | reject_always
}

// PermissionRequest 是交给 UI 的权限请求。
type PermissionRequest struct {
	Title    string             `json:"title"`
	Options  []PermissionOption `json:"options"`
	ToolCall ToolCallSnapshot   `json:"toolCall"`
}

// ConfigOption 是会话级配置项（模式 / 模型 / 推理等级等）。
type ConfigOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	CurrentValue string `json:"currentValue"`
}

// AgentEvent 是归一化事件。一次 session/update 可能产生 0..N 个事件。
type AgentEvent struct {
	Type              EventType          `json:"type"`
	Text              string             `json:"text,omitempty"`
	MessageID         string             `json:"messageId,omitempty"`
	Plan              []PlanEntry        `json:"plan,omitempty"`
	ToolCall          *ToolCallSnapshot  `json:"toolCall,omitempty"`
	PermissionRequest *PermissionRequest `json:"permissionRequest,omitempty"`
	Used              int                `json:"used,omitempty"`
	Size              int                `json:"size,omitempty"`
	Cost              *Money             `json:"cost,omitempty"`
	Severity          string             `json:"severity,omitempty"`
	Title             string             `json:"title,omitempty"`
	Description       string             `json:"description,omitempty"`
	ConfigOptions     []ConfigOption     `json:"configOptions,omitempty"`
	StopReason        string             `json:"stopReason,omitempty"`
	// ErrorMessage 是回合失败时的错误原文（stopReason=error 时非空）。
	//
	// 保留了它，上层才能把"额度耗尽/模型不可用/网络问题"区分开——
	// 实测：账户额度耗尽时 agent 报 unrecognized_model，
	// 只看 stopReason 会误判成配置错误。
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// AcpError 是可返回给上层的协议错误。
type AcpError struct {
	Code    int
	Message string
	Data    string
}

func (e *AcpError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Data != "" {
		return e.Message + ": " + e.Data
	}
	return e.Message
}

// TokenUsage 是一轮的 token 用量（来自 PromptResponse.usage，权威值）。
type TokenUsage struct {
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
	CachedRead   int64 `json:"cachedReadTokens,omitempty"`
	CachedWrite  int64 `json:"cachedWriteTokens,omitempty"`
	TotalTokens  int64 `json:"totalTokens"`
}

// TurnResult 是一次 prompt 的结局。
type TurnResult struct {
	StopReason string // end_turn | cancelled | max_tokens | max_turn_requests | refusal | error
	Error      *AcpError
	// Usage 是本轮 token 用量（agent 未上报时为零值）。
	Usage TokenUsage
	// ErrorMessage 是失败时的错误原文（成功时为空）。
	ErrorMessage string
	// Cost 是本轮费用（agent 未上报时为 nil）。
	Cost *Money
}

// MCPServerConfig 是一个要交给 agent 的 MCP 服务器（stdio 形态）。
type MCPServerConfig struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Env     []string `json:"env,omitempty"` // KEY=VALUE
}

// OpenSessionInput 是开新会话的输入。
type OpenSessionInput struct {
	Cwd          string
	SystemPrompt string
	// MCPServers 是交给 agent 的工具服务器（docs/02 §3.5 的 gameflow-tools）。
	MCPServers []MCPServerConfig
}

// PromptBlock 是一次 prompt 里的一个内容块。
type PromptBlock struct {
	Kind string // text | image | resource_link
	Text string
	URI  string
	MIME string
	Name string
	Data []byte
}

// PromptInput 是一次 prompt。
type PromptInput struct {
	Blocks []PromptBlock
}

// ConfigOptionInput 是设置会话配置项的输入。
type ConfigOptionInput struct {
	OptionID string
	ValueID  string
	Boolean  *bool
}

// PermissionDecision 是权限请求的裁决结果。
type PermissionDecision struct {
	Allowed  bool
	OptionID string // 为空且 Allowed=false 时按 cancelled 回给 agent
}

// PermissionHandler 由上层注入：策略路由、超时、默认拒绝都在实现侧决定。
type PermissionHandler func(ctx context.Context, req PermissionRequest) (PermissionDecision, error)

// AgentHandle 是一个已连接的 agent 进程。
type AgentHandle interface {
	ID() string
	Info() AgentInfo
	Caps() AgentCapabilities
	OpenSession(ctx context.Context, input OpenSessionInput) (SessionHandle, error)
	// ResumeSession 续接一个已存在的会话（docs/03 §7.3：断线恢复）。
	// 仅当 Caps().SessionResume 为真时可用；不支持时返回 ErrResumeUnsupported。
	ResumeSession(ctx context.Context, input ResumeSessionInput) (SessionHandle, error)
	Close(ctx context.Context) error
	// Done 在 agent 进程退出后关闭，供上层做**意外断线检测**。
	//
	// 为什么必须有：没有它时，agent 崩溃（模型服务不可用、进程被 OOM 杀、
	// npx 失败）在编排器眼里与"agent 正在忙"完全无法区分——
	// 阶段永远停在 running，用户看到"很努力但推不动"。
	Done() <-chan struct{}
}

// ErrResumeUnsupported 表示该 agent 不支持续接会话。
var ErrResumeUnsupported = errors.New("acpclient: 该 agent 不支持会话续接（sessionResume）")

// ResumeSessionInput 是续接会话的输入。
type ResumeSessionInput struct {
	Cwd string
	// SessionID 是 agent 原生的会话 ID（存在阶段文档的 sessions.*.nativeSessionId）。
	SessionID  string
	MCPServers []MCPServerConfig
}

// SessionHandle 是一个 ACP 会话。
type SessionHandle interface {
	SessionID() string
	Events() <-chan AgentEvent
	Prompt(ctx context.Context, input PromptInput) (TurnResult, error)
	Cancel()
	SetConfig(ctx context.Context, option ConfigOptionInput) error
	Close(ctx context.Context) error
}
