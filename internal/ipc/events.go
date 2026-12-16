package ipc

import (
	"fmt"
	"sort"
)

// EventType 是 `core/event` 事件类型的封闭集合（docs/03 §2.3）。
//
// 文档明确规定："type 只能取登记的值。新增事件类型必须先改本节与
// docs/06 §3.7 的枚举，否则事件写入校验失败——不允许随手加一个事件名。"
//
// 为什么这条约束重要：旧原型用同一个 gate_pass 表达四种含义，
// 导致"任何一个通过都被误认为阶段完成"。封闭集合强制每个事件只有一种语义。
type EventType string

// 级别对照（docs/03 §2.3 的表格）。
const (
	// L-check
	EventCheckEvaluated EventType = "check.evaluated"
	// L-gate
	EventGateReported EventType = "gate.reported"
	// L-review
	EventReviewCompleted EventType = "review.completed"
	// L-signoff
	EventSignoffSigned      EventType = "signoff.signed"
	EventSignoffRequested   EventType = "signoff.requested"
	EventSignoffRevoked     EventType = "signoff.revoked"
	EventSignoffReconfirmed EventType = "signoff.reconfirmed"
	EventSignoffReopened    EventType = "signoff.reopened"
	// L-stale
	EventStaleMarked  EventType = "stale.marked"
	EventStaleCleared EventType = "stale.cleared"
	// L-stage
	EventStageTransition         EventType = "stage.transition"
	EventStageTransitionRejected EventType = "stage.transition.rejected"
	EventStageTransitionIgnored  EventType = "stage.transition.ignored"
	// L-system
	EventConfigChanged EventType = "config.changed"
)

// 以下是实现过程中新增、并已登记进 docs/03 §2.3 扩展表的类型。
//
// 分类原则：它们都是**观察类**事件（给 UI/日志看），不参与"阶段是否通过"的判定。
// `stage.transition` 仍是唯一能改变阶段状态的事件。
const (
	// 编排进度
	EventOrchestratorAdvanced EventType = "orchestrator.advanced"
	EventMilestoneStopped     EventType = "milestone.stopped"
	EventStageDiagnosed       EventType = "stage.diagnosed"
	EventGateError            EventType = "gate.error"

	// 审查编排
	EventReviewAuto      EventType = "review.auto"
	EventReviewEscalated EventType = "review.escalated"
	EventReviewFailed    EventType = "review.failed"
	EventReviseSent      EventType = "revise.sent"
	EventReviseFailed    EventType = "revise.failed"

	// 视觉
	EventVisionSubmitted EventType = "vision.submitted"
	EventVisionFailed    EventType = "vision.failed"

	// agent 与用量
	EventAgentConnected      EventType = "agent.connected"
	EventAgentDisconnected   EventType = "agent.disconnected"
	EventAgentEvent          EventType = "agent.event"
	EventAgentTurn           EventType = "agent.turn"
	EventAgentTurnStarted    EventType = "agent.turn.started"
	EventAgentUsage          EventType = "agent.usage"
	EventAgentPermissionAuto EventType = "agent.permission.auto"
	EventAgentPermission     EventType = "agent.permission"
	EventSessionOpened       EventType = "session.opened"

	// 项目与引擎
	EventProjectInitialized EventType = "project.initialized"
	EventEngineScaffolded   EventType = "engine.scaffolded"
	EventEngineBuilt        EventType = "engine.built"
	EventImpactAnalyzed     EventType = "impact.analyzed"

	// 门禁检查项（细粒度证据流出）
	EventCheckNote  EventType = "note"
	EventCheckImage EventType = "image"
)

// registeredEvents 是全部合法事件类型。
var registeredEvents = map[EventType]bool{
	EventCheckEvaluated:          true,
	EventGateReported:            true,
	EventReviewCompleted:         true,
	EventSignoffSigned:           true,
	EventSignoffRequested:        true,
	EventSignoffRevoked:          true,
	EventSignoffReconfirmed:      true,
	EventSignoffReopened:         true,
	EventStaleMarked:             true,
	EventStaleCleared:            true,
	EventStageTransition:         true,
	EventStageTransitionRejected: true,
	EventStageTransitionIgnored:  true,
	EventConfigChanged:           true,

	EventOrchestratorAdvanced: true,
	EventMilestoneStopped:     true,
	EventStageDiagnosed:       true,
	EventGateError:            true,
	EventReviewAuto:           true,
	EventReviewEscalated:      true,
	EventReviewFailed:         true,
	EventReviseSent:           true,
	EventReviseFailed:         true,
	EventVisionSubmitted:      true,
	EventVisionFailed:         true,
	EventAgentConnected:       true,
	EventAgentDisconnected:    true,
	EventAgentEvent:           true,
	EventAgentTurn:            true,
	EventAgentTurnStarted:     true,
	EventAgentUsage:           true,
	EventAgentPermissionAuto:  true,
	EventAgentPermission:      true,
	EventSessionOpened:        true,
	EventProjectInitialized:   true,
	EventEngineScaffolded:     true,
	EventEngineBuilt:          true,
	EventImpactAnalyzed:       true,
	EventCheckNote:            true,
	EventCheckImage:           true,
}

// IsRegistered 判断事件类型是否已登记（docs/03 §2.3 的封闭性规则）。
func IsRegistered(t string) bool { return registeredEvents[EventType(t)] }

// ValidateEventType 校验事件类型；未登记时返回错误。
//
// 这个函数是"封闭集合"规则的执行点：新增事件必须先登记，
// 否则写入会被拒绝，从而不允许"随手加一个事件名"。
func ValidateEventType(t string) error {
	if t == "" {
		return fmt.Errorf("ipc: 事件缺少 type")
	}
	if !IsRegistered(t) {
		return fmt.Errorf("ipc: 未登记的事件类型 %q（docs/03 §2.3 要求先登记再使用）", t)
	}
	return nil
}

// RegisteredTypes 返回全部已登记类型（供测试与文档核对）。
func RegisteredTypes() []string {
	out := make([]string, 0, len(registeredEvents))
	for t := range registeredEvents {
		out = append(out, string(t))
	}
	return out
}

// StateChangingEvents 返回能改变阶段状态的事件类型。
//
// 文档规定：`stage.transition*` 是**唯一**能改变阶段状态的。
// 这个函数让该规则可被测试守护。
func StateChangingEvents() []string {
	return []string{
		string(EventStageTransition),
		string(EventStageTransitionRejected),
		string(EventStageTransitionIgnored),
	}
}

// AllEventTypes 返回全部登记的事件类型（供守护测试枚举）。
//
// 返回排好序的副本，调用方不能篡改登记表。
func AllEventTypes() []EventType {
	out := make([]EventType, 0, len(registeredEvents))
	for t := range registeredEvents {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
