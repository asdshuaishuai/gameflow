package workflow

import (
	"fmt"
	"sort"
	"time"
)

// Event 是驱动状态机的事件（docs/03 §2.2 的"事件"列）。
type Event string

const (
	EvStart          Event = "START"
	EvAgentEnd       Event = "AGENT_END"
	EvCancel         Event = "CANCEL"
	EvPause          Event = "PAUSE"
	EvResume         Event = "RESUME"
	EvEvaluate       Event = "EVALUATE"
	EvReviewEnd      Event = "REVIEW_END"
	EvSign           Event = "SIGN"
	EvRedo           Event = "REDO"
	EvReopen         Event = "REOPEN"
	EvUpstreamChange Event = "UPSTREAM_CHANGE"
)

// AllEvents 列出全部事件。
func AllEvents() []Event {
	return []Event{EvStart, EvAgentEnd, EvCancel, EvPause, EvResume, EvEvaluate,
		EvReviewEnd, EvSign, EvRedo, EvReopen, EvUpstreamChange}
}

// GateFacts 是 EVALUATE 的输入。
type GateFacts struct {
	Overall  string // pass | fail | not_applicable
	Revision int64
	Path     string
}

// ReviewFacts 是 REVIEW_END 的输入。
type ReviewFacts struct {
	Verdict string // pass | fail
	Path    string
}

// Input 携带守卫需要的全部事实。状态机不读环境、不读时钟（docs/02 A5）。
type Input struct {
	// Now 供需要时间戳的转移使用（空则由状态机取当前时间）。
	Now string
	// AGENT_END
	StopReason string
	// EVALUATE
	Gate *GateFacts
	// REVIEW_END
	Review *ReviewFacts
	// SIGN
	HasSignPermission    bool
	WarningsAcknowledged bool
	// G12：模板声明 gateMode: none 的阶段，签署需显式确认"本阶段无机器门禁"
	NoGateAcknowledged bool
	// REOPEN
	ReopenConfirmed bool
	// UPSTREAM_CHANGE
	UpstreamAffects bool
	// 审查轮次上限（默认 3）
	MaxReviewRounds int
	// SIGN：签署绑定的产出指纹（由引擎在签署时计算）
	BaselineHash string
	// 自由文本原因，写入 stage.transition.cause
	Cause string
}

func (in Input) maxRounds() int {
	if in.MaxReviewRounds > 0 {
		return in.MaxReviewRounds
	}
	return 3
}

// EventRecord 要写入事件日志的一条记录（docs/03 §2.3 的封闭类型集）。
type EventRecord struct {
	Type       string         `json:"type"`
	Transition string         `json:"transition,omitempty"`
	From       Status         `json:"from,omitempty"`
	To         Status         `json:"to,omitempty"`
	Event      Event          `json:"event,omitempty"`
	Cause      string         `json:"cause,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	Extra      map[string]any `json:"extra,omitempty"`
}

// Result 是一次 Apply 的结果。
type Result struct {
	// Applied 为 true 表示状态已改变（含幂等标记场景）。
	Applied    bool   `json:"applied"`
	Ignored    bool   `json:"ignored"`
	Rejected   bool   `json:"rejected"`
	Transition string `json:"transition,omitempty"`
	From       Status `json:"from"`
	To         Status `json:"to"`
	Reason     string `json:"reason,omitempty"`
	// AllowedEvents 在拒绝时给出该状态下的合法事件，便于 UI 提示与测试。
	AllowedEvents []Event       `json:"allowedEvents,omitempty"`
	Events        []EventRecord `json:"events"`
}

// Transition 是转移表中的一行。
type Transition struct {
	ID            string
	From          Status
	FromNonSigned bool // T16 专用：任意非 signed
	Event         Event
	Guard         func(*Stage, Input) error
	Apply         func(*Stage, Input)
	Effects       []string
}

// Table 返回 19 条转移（docs/03 §2.2，顺序与文档一致）。
func Table() []Transition {
	return []Transition{
		{ID: "T1", From: StatusIdle, Event: EvStart,
			Apply:   func(s *Stage, _ Input) { s.Status = StatusRunning; s.Flags.NeedsHuman = false; s.HaltedReason = "" },
			Effects: []string{"session.created"}},
		{ID: "T2", From: StatusHalted, Event: EvStart,
			Apply:   func(s *Stage, _ Input) { s.Status = StatusRunning; s.Flags.NeedsHuman = false; s.HaltedReason = "" },
			Effects: []string{"session.reused"}},
		{ID: "T3", From: StatusRunning, Event: EvAgentEnd,
			Guard: func(_ *Stage, in Input) error {
				if in.StopReason == "end_turn" {
					return nil
				}
				return fmt.Errorf("stopReason=%q 不是 end_turn", in.StopReason)
			},
			Apply:   func(s *Stage, _ Input) { s.Status = StatusGatable; s.Flags.Paused = false },
			Effects: []string{"auto.evaluate"}},
		{ID: "T4", From: StatusRunning, Event: EvAgentEnd,
			Guard: func(_ *Stage, in Input) error {
				if in.StopReason != "" && in.StopReason != "end_turn" {
					return nil
				}
				return fmt.Errorf("stopReason 不是异常结束: %q", in.StopReason)
			},
			Apply: func(s *Stage, in Input) {
				s.Status = StatusHalted
				s.Flags.Paused = false
				s.HaltedReason = in.StopReason
			}},
		{ID: "T5", From: StatusRunning, Event: EvCancel,
			Apply: func(s *Stage, _ Input) {
				s.Status = StatusHalted
				s.Flags.Paused = false
				s.HaltedReason = "cancelled"
			},
			Effects: []string{"session.cancel"}},
		{ID: "T6", From: StatusRunning, Event: EvPause,
			Apply: func(s *Stage, _ Input) { s.Flags.Paused = true }},
		{ID: "T7", From: StatusGatable, Event: EvEvaluate,
			Guard: func(_ *Stage, in Input) error {
				if in.Gate != nil && in.Gate.Overall == "pass" {
					return nil
				}
				return fmt.Errorf("门禁未全过")
			},
			Apply: func(s *Stage, in Input) {
				s.Status = StatusReviewing
				s.CurrentGate = &GateRef{Revision: in.Gate.Revision, Overall: in.Gate.Overall, Path: in.Gate.Path}
			},
			Effects: []string{"gate.reported", "review.session.created"}},
		{ID: "T8", From: StatusGatable, Event: EvEvaluate,
			Guard: func(_ *Stage, in Input) error {
				if in.Gate != nil && in.Gate.Overall != "pass" && in.Gate.Overall != "not_applicable" {
					return nil
				}
				return fmt.Errorf("门禁没有失败")
			},
			Apply: func(s *Stage, in Input) {
				s.Status = StatusHalted
				s.HaltedReason = "gate_fail"
				s.CurrentGate = &GateRef{Revision: in.Gate.Revision, Overall: in.Gate.Overall, Path: in.Gate.Path}
			},
			Effects: []string{"gate.reported"}},
		{ID: "T9", From: StatusReviewing, Event: EvReviewEnd,
			Guard: func(_ *Stage, in Input) error {
				if in.Review != nil && in.Review.Verdict == "pass" {
					return nil
				}
				return fmt.Errorf("审查未通过")
			},
			Apply: func(s *Stage, in Input) {
				s.Status = StatusSignable
				s.Flags.NeedsHuman = false
				s.CurrentReview = &ReviewRef{Round: s.Rounds.Review + 1, Verdict: in.Review.Verdict, Path: in.Review.Path}
				s.Rounds.Review++
			},
			Effects: []string{"review.completed", "notify.sign_request"}},
		{ID: "T10", From: StatusReviewing, Event: EvReviewEnd,
			Guard: func(s *Stage, in Input) error {
				if in.Review != nil && in.Review.Verdict == "fail" && s.Rounds.Review+1 < in.maxRounds() {
					return nil
				}
				return fmt.Errorf("审查未失败，或轮次已耗尽")
			},
			Apply: func(s *Stage, in Input) {
				s.Status = StatusRunning
				s.Rounds.Review++
				s.CurrentReview = &ReviewRef{Round: s.Rounds.Review, Verdict: in.Review.Verdict, Path: in.Review.Path}
				s.Rounds.Production++
			},
			Effects: []string{"review.completed", "session.reprompt"}},
		{ID: "T11", From: StatusReviewing, Event: EvReviewEnd,
			Guard: func(s *Stage, in Input) error {
				if in.Review != nil && in.Review.Verdict == "fail" && s.Rounds.Review+1 >= in.maxRounds() {
					return nil
				}
				return fmt.Errorf("审查未失败，或轮次未耗尽")
			},
			Apply: func(s *Stage, in Input) {
				s.Status = StatusHalted
				s.Flags.NeedsHuman = true
				s.HaltedReason = "review_exceeded"
				s.Rounds.Review++
				s.CurrentReview = &ReviewRef{Round: s.Rounds.Review, Verdict: in.Review.Verdict, Path: in.Review.Path}
			},
			Effects: []string{"review.completed"}},
		{ID: "T12", From: StatusSignable, Event: EvSign,
			Guard: canSignGuard,
			Apply: func(s *Stage, in Input) {
				s.Status = StatusSigned
				// SignedAt 必须在这里写入：它是"何时签的字"的唯一权威来源。
				// 早期漏了这一行，导致账本有记录而阶段文档 signedAt 为空
				// （实测发现：可审计性依赖的字段不能靠下游补）。
				signedAt := in.Now
				if signedAt == "" {
					signedAt = time.Now().UTC().Format(time.RFC3339)
				}
				s.Signoff = &Signoff{
					SignedAt:     signedAt,
					GateRevision: s.CurrentGate.Revision,
					BaselineHash: in.BaselineHash,
					SignedBy:     "user:local",
				}
			},
			Effects: []string{"signoff.signed", "stale.cleared"}},
		{ID: "T13", From: StatusSignable, Event: EvRedo,
			Apply: func(s *Stage, in Input) {
				s.Status = StatusRunning
				s.Rounds.Production++
			},
			Effects: []string{"stage.transition"}},
		{ID: "T14", From: StatusSigned, Event: EvReopen,
			Guard: func(_ *Stage, in Input) error {
				if in.ReopenConfirmed {
					return nil
				}
				return fmt.Errorf("REOPEN 需要显式确认")
			},
			Apply: func(s *Stage, _ Input) {
				s.Status = StatusIdle
				s.Signoff = nil
			},
			Effects: []string{"signoff.reopened", "stale.marked"}},
		{ID: "T15", From: StatusGatable, Event: EvEvaluate,
			Guard: func(s *Stage, in Input) error {
				if s.GateModeNone {
					return nil
				}
				return fmt.Errorf("该阶段不适用空门禁（gateMode 不是 none）")
			},
			Apply: func(s *Stage, in Input) {
				s.Status = StatusReviewing
				s.CurrentGate = &GateRef{Revision: in.Gate.Revision, Overall: "not_applicable", Path: in.Gate.Path}
			},
			Effects: []string{"gate.reported", "review.session.created"}},
		{ID: "T16", FromNonSigned: true, Event: EvUpstreamChange,
			Apply: func(s *Stage, in Input) {
				s.Flags.Stale = true
			},
			Effects: []string{"stale.marked"}},
		{ID: "T17", From: StatusSigned, Event: EvUpstreamChange,
			Guard: func(_ *Stage, in Input) error {
				if in.UpstreamAffects {
					return nil
				}
				return fmt.Errorf("上游变更未影响该阶段")
			},
			Apply: func(s *Stage, _ Input) {
				s.Status = StatusSignable
				s.Flags.Stale = true
				s.Signoff = nil
			},
			Effects: []string{"signoff.revoked", "stale.marked"}},
		{ID: "T18", From: StatusReviewing, Event: EvCancel,
			Apply: func(s *Stage, _ Input) {
				s.Status = StatusHalted
				s.HaltedReason = "cancelled"
			},
			Effects: []string{"review.session.cancel"}},
		{ID: "T19", From: StatusRunning, Event: EvResume,
			Guard: func(s *Stage, _ Input) error {
				if s.Flags.Paused {
					return nil
				}
				return fmt.Errorf("阶段未处于暂停状态")
			},
			Apply: func(s *Stage, _ Input) { s.Flags.Paused = false }},
	}
}

// canSignGuard 是 T12 的守卫：docs/03 §3.6 的 canSign 五条件 + 签署权限。
func canSignGuard(s *Stage, in Input) error {
	if s.Status != StatusSignable {
		return fmt.Errorf("状态不是 signable")
	}
	if s.CurrentGate == nil {
		return fmt.Errorf("缺少门禁报告")
	}
	gateOK := s.CurrentGate.Overall == "pass" ||
		(s.CurrentGate.Overall == "not_applicable" && in.NoGateAcknowledged)
	if !gateOK {
		return fmt.Errorf("门禁未通过（overall=%s）", s.CurrentGate.Overall)
	}
	if s.CurrentReview == nil || s.CurrentReview.Verdict != "pass" {
		return fmt.Errorf("审查未通过")
	}
	if s.Flags.Stale {
		return fmt.Errorf("阶段已 stale（上游已变更），需重新复核")
	}
	if !in.WarningsAcknowledged {
		return fmt.Errorf("警告未逐条确认")
	}
	if !in.HasSignPermission {
		return fmt.Errorf("缺少签署权限")
	}
	return nil
}

// idempotent 判断某个 (状态, 事件) 是否是"重复到达的幂等输入"，
// 这类输入不改变状态但也不算非法（docs/03 §2.2 设计规则）。
func idempotent(s *Stage, ev Event) bool {
	return ev == EvPause && s.Status == StatusRunning && s.Flags.Paused
}

// allowedEvents 返回某状态下可用的事件（拒绝时用于提示）。
func allowedEvents(st Status, gateModeNone bool) []Event {
	set := map[Event]bool{}
	for _, t := range Table() {
		ok := t.From == st || (t.FromNonSigned && st != StatusSigned)
		if !ok {
			continue
		}
		if t.ID == "T15" && !gateModeNone {
			// T15 仍需出现在 EVALUATE 的候选里；由守卫判定
		}
		set[t.Event] = true
	}
	out := make([]Event, 0, len(set))
	for e := range set {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Apply 对阶段应用一个事件。
//
// 语义（docs/03 §2.2）：
//   - 有匹配转移且守卫通过 → 应用，写 stage.transition
//   - 重复的幂等输入 → 写 stage.transition.ignored，状态不变
//   - 其余 → 拒绝，写 stage.transition.rejected，状态不变
//
// 无论哪条路径都不会返回 Go error：拒绝是可观测的业务结果，不是异常。
func Apply(st *Stage, ev Event, in Input) Result {
	from := st.Status

	// 幂等输入优先判定（不改变状态）。
	if idempotent(st, ev) {
		return Result{
			Ignored: true,
			From:    from,
			To:      from,
			Reason:  "重复的幂等输入",
			Events: []EventRecord{{
				Type: "stage.transition.ignored", From: from, Event: ev, Reason: "重复的幂等输入",
			}},
		}
	}

	var matched []Transition
	for _, t := range Table() {
		inFrom := t.From == from || (t.FromNonSigned && from != StatusSigned)
		if inFrom && t.Event == ev {
			matched = append(matched, t)
		}
	}

	if len(matched) == 0 {
		return reject(from, ev, "未列出该 (状态, 事件) 组合", false)
	}

	var lastGuardErr error
	for _, t := range matched {
		if t.Guard != nil {
			if err := t.Guard(st, in); err == nil {
				return applyTransition(st, t, from, in)
			} else {
				lastGuardErr = err
			}
		} else {
			return applyTransition(st, t, from, in)
		}
	}

	reason := "守卫未通过"
	if lastGuardErr != nil {
		reason = fmt.Sprintf("%s 守卫未通过：%s", matched[len(matched)-1].ID, lastGuardErr.Error())
	}
	return reject(from, ev, reason, matched[0].ID != "")
}

func applyTransition(st *Stage, t Transition, from Status, in Input) Result {
	next := cloneStage(st)
	t.Apply(next, in)
	*st = *next

	events := []EventRecord{{
		Type:       "stage.transition",
		Transition: t.ID,
		From:       from,
		To:         st.Status,
		Event:      t.Event,
		Cause:      in.Cause,
	}}
	for _, eff := range t.Effects {
		if eff == "stage.transition" {
			continue // 转移事件已单独写
		}
		events = append(events, EventRecord{Type: eff, Transition: t.ID, From: from, To: st.Status})
	}

	return Result{
		Applied:    true,
		Transition: t.ID,
		From:       from,
		To:         st.Status,
		Events:     events,
	}
}

func reject(from Status, ev Event, reason string, _ bool) Result {
	return Result{
		Rejected:      true,
		From:          from,
		To:            from,
		Reason:        reason,
		AllowedEvents: allowedEvents(from, false),
		Events: []EventRecord{{
			Type: "stage.transition.rejected", From: from, Event: ev, Reason: reason,
		}},
	}
}

// cloneStage 深拷贝，保证拒绝路径绝不改动原对象。
func cloneStage(s *Stage) *Stage {
	c := *s
	if s.CurrentGate != nil {
		g := *s.CurrentGate
		c.CurrentGate = &g
	}
	if s.CurrentReview != nil {
		r := *s.CurrentReview
		c.CurrentReview = &r
	}
	if s.Signoff != nil {
		so := *s.Signoff
		if s.Signoff.WarningsAcked != nil {
			so.WarningsAcked = append([]string(nil), s.Signoff.WarningsAcked...)
		}
		c.Signoff = &so
	}
	if s.Sessions.Producer != nil {
		p := *s.Sessions.Producer
		c.Sessions.Producer = &p
	}
	if s.Sessions.Reviewer != nil {
		r := *s.Sessions.Reviewer
		c.Sessions.Reviewer = &r
	}
	if s.Sessions.Vision != nil {
		v := *s.Sessions.Vision
		c.Sessions.Vision = &v
	}
	return &c
}
