// Package v1 把 ACP v1 的 session/update 变体映射成领域事件。
//
// 唯一职责：协议 → 领域。任何上游代码都不该看到 acp.* 类型。
package v1

import (
	"github.com/coder/acp-go-sdk"

	"gameflow/internal/acpclient/domain"
)

// TextOf 从内容块里取出纯文本；非文本块返回空串。
func TextOf(c acp.ContentBlock) string {
	if c.Text != nil {
		return c.Text.Text
	}
	return ""
}

// StopReasonOf 归一化停止原因。
func StopReasonOf(r acp.StopReason) string {
	switch r {
	case acp.StopReasonEndTurn:
		return "end_turn"
	case acp.StopReasonCancelled:
		return "cancelled"
	case acp.StopReasonMaxTokens:
		return "max_tokens"
	case acp.StopReasonMaxTurnRequests:
		return "max_turn_requests"
	case acp.StopReasonRefusal:
		return "refusal"
	default:
		s := string(r)
		if s == "" {
			return "error"
		}
		return s
	}
}

// Events 把一次 session/update 转成领域事件（0..N 个）。
//
// 未识别的变体返回空切片而不是报错：协议允许新增更新类型，客户端应忽略未知项
// 而不是让整个会话失败（前向兼容）。
func Events(n acp.SessionNotification) []domain.AgentEvent {
	u := n.Update

	switch {
	case u.AgentMessageChunk != nil:
		ev := domain.AgentEvent{
			Type: domain.EventAgentMessageChunk,
			Text: TextOf(u.AgentMessageChunk.Content),
		}
		if u.AgentMessageChunk.MessageId != nil {
			ev.MessageID = string(*u.AgentMessageChunk.MessageId)
		}
		return []domain.AgentEvent{ev}

	case u.AgentThoughtChunk != nil:
		ev := domain.AgentEvent{
			Type: domain.EventAgentThoughtChunk,
			Text: TextOf(u.AgentThoughtChunk.Content),
		}
		if u.AgentThoughtChunk.MessageId != nil {
			ev.MessageID = string(*u.AgentThoughtChunk.MessageId)
		}
		return []domain.AgentEvent{ev}

	case u.ToolCall != nil:
		tc := u.ToolCall
		return []domain.AgentEvent{{
			Type: domain.EventToolCall,
			ToolCall: &domain.ToolCallSnapshot{
				ID:     string(tc.ToolCallId),
				Title:  tc.Title,
				Kind:   string(tc.Kind),
				Status: string(tc.Status),
			},
		}}

	case u.ToolCallUpdate != nil:
		tc := u.ToolCallUpdate
		snap := &domain.ToolCallSnapshot{ID: string(tc.ToolCallId)}
		if v, ok := tc.Title.Value(); ok {
			snap.Title = v
		}
		if v, ok := tc.Kind.Value(); ok {
			snap.Kind = string(v)
		}
		if v, ok := tc.Status.Value(); ok {
			snap.Status = string(v)
		}
		return []domain.AgentEvent{{Type: domain.EventToolCallUpdate, ToolCall: snap}}

	case u.Plan != nil:
		entries := make([]domain.PlanEntry, 0, len(u.Plan.Entries))
		for _, e := range u.Plan.Entries {
			entries = append(entries, domain.PlanEntry{
				Content:  e.Content,
				Priority: string(e.Priority),
				Status:   string(e.Status),
			})
		}
		return []domain.AgentEvent{{Type: domain.EventPlan, Plan: entries}}

	case u.UsageUpdate != nil:
		ev := domain.AgentEvent{
			Type: domain.EventUsageUpdate,
			Used: int(u.UsageUpdate.Used),
			Size: int(u.UsageUpdate.Size),
		}
		if u.UsageUpdate.Cost != nil {
			ev.Cost = &domain.Money{
				Amount:   u.UsageUpdate.Cost.Amount,
				Currency: u.UsageUpdate.Cost.Currency,
			}
		}
		return []domain.AgentEvent{ev}

	case u.Notice != nil:
		ev := domain.AgentEvent{
			Type:     domain.EventNotice,
			Title:    u.Notice.Title,
			Severity: string(u.Notice.Severity),
		}
		if u.Notice.Description != nil {
			ev.Description = *u.Notice.Description
		}
		return []domain.AgentEvent{ev}

	case u.CurrentModeUpdate != nil, u.ConfigOptionUpdate != nil:
		// 配置变更不产生对话流事件；会话状态由 SetConfig 的响应方维护。
		return nil
	}

	return nil
}
