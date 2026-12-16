// Package milestone 实现"运行到里程碑"（docs/07 M2 的交付项）。
//
// 语义：给定目标阶段，编排器自动连续推进各阶段
// （开始 → 产出 → 门禁 → 审查 → 返工），直到满足以下任一**停下条件**：
//
//  1. 目标阶段已签署（完成）
//  2. 遇到必须人工介入的地方：签署（L3）、审查轮次耗尽、门禁无法判定
//  3. 预算耗尽：阶段数 / 时长 / 花费
//  4. agent 不可用或出错
//
// 核心设计：**停下不是失败**。每次都明确告诉调用方"停在哪、为什么停、下一步做什么"，
// 这比"跑完一整轮再报错"有用得多。
//
// 本包是纯逻辑：输入是各阶段状态与预算，输出是"该做什么"；
// 真正的动作执行在 Core 里，这样可以完整单测决策逻辑。
package milestone

import (
	"fmt"
	"strings"

	"gameflow/internal/workflow"
)

// Mode 是运行模式。
type Mode string

const (
	// ModeToMilestone 推进到目标阶段签署为止。
	ModeToMilestone Mode = "to_milestone"
	// ModeToSignoff 推进到"需要人签署"就停（最常用：人只想被叫去签字）。
	ModeToSignoff Mode = "to_signoff"
	// ModeSingleStage 只推进当前阶段。
	ModeSingleStage Mode = "single_stage"
)

// StopReason 是停下的原因（可枚举，便于 UI 与日志）。
type StopReason string

const (
	// StopTargetReached 目标达成。
	StopTargetReached StopReason = "target_reached"
	// StopNeedsSignoff 等人签署（L3 必须是人的动作）。
	StopNeedsSignoff StopReason = "needs_signoff"
	// StopNeedsHuman 需要人工裁决（审查耗尽 / 反复失败）。
	StopNeedsHuman StopReason = "needs_human"
	// StopGateError 门禁无法判定（不是产出不合格）。
	StopGateError StopReason = "gate_error"
	// StopGateFail 门禁未通过，需补产出。
	StopGateFail StopReason = "gate_fail"
	// StopBudgetExhausted 预算耗尽。
	StopBudgetExhausted StopReason = "budget_exhausted"
	// StopAgentUnavailable agent 不可用或出错。
	StopAgentUnavailable StopReason = "agent_unavailable"
	// StopBlockedByDeps 上游未签署（不该自己推进）。
	StopBlockedByDeps StopReason = "blocked_by_deps"
	// StopNothingToDo 已达成，无事可做。
	StopNothingToDo StopReason = "nothing_to_do"
)

// Budget 是运行预算（防止无人值守跑飞）。
type Budget struct {
	// MaxStages 是最多推进几个阶段（0 = 不限制）。
	MaxStages int `json:"maxStages,omitempty"`
	// MaxDurationSec 是总时长上限（0 = 不限制）。
	MaxDurationSec int `json:"maxDurationSec,omitempty"`
	// MaxCostUSD 是花费上限（0 = 不限制）。
	MaxCostUSD float64 `json:"maxCostUsd,omitempty"`
	// MaxReviewRounds 是单阶段审查轮次上限。
	MaxReviewRounds int `json:"maxReviewRounds,omitempty"`
}

// State 是决策所需的输入快照。
type State struct {
	// Stages 是 1..10 的阶段状态（缺失表示不存在）。
	Stages map[int]*workflow.Stage
	// Target 是目标阶段（1..10）。
	Target int
	Mode   Mode
	// Current 是当前关注的阶段（通常是正在跑的那个）。
	Current int

	// Deps 是阶段依赖图。
	Deps map[int][]int

	// 预算与已用量
	Budget         Budget
	StagesAdvanced int
	ElapsedSec     int
	CostUSD        float64

	// 环境
	AgentAvailable bool
	// LastError 是最近一次动作的错误（非空时优先停下报告）。
	LastError string
}

// Decision 是编排决策。
type Decision struct {
	// Stop 为真表示应该停下。
	Stop   bool
	Reason StopReason
	// Message 是给人看的一句话。
	Message string
	// NextAction 是可执行的下一步建议。
	NextAction string
	// NextStage 是接下来要推进的阶段（Stop=false 时有效）。
	NextStage int
	// Action 是要对该阶段做的动作。
	Action Action
}

// Action 是编排器要执行的动作。
type Action string

const (
	// ActionStartStage 开始阶段（T1/T2）。
	ActionStartStage Action = "start_stage"
	// ActionRunGate 跑门禁。
	ActionRunGate Action = "run_gate"
	// ActionRequestReview 发起审查。
	ActionRequestReview Action = "request_review"
	// ActionWaitSignoff 等待人签署（不自动做）。
	ActionWaitSignoff Action = "wait_signoff"
	// ActionWaitHuman 等待人工裁决。
	ActionWaitHuman Action = "wait_human"
	// ActionSkipToNext 当前阶段已签署，进入下一个。
	ActionSkipToNext Action = "skip_to_next"
	// ActionWaitTurn agent 回合进行中，编排器只等待，不算推进。
	//
	// 与 ActionStartStage 分开是必要的：早期把"等待"复用成 start_stage，
	// 结果每轮等待都被计入阶段推进数，预算被瞬间耗光（实测：maxStages=6
	// 时 6 次全是等同一个阶段，一个阶段都没往前推）。
	ActionWaitTurn Action = "wait_turn"
)

// Decide 计算下一步编排决策。
//
// 纯函数：同样的状态永远得到同样的决策（便于测试与回放）。
func Decide(s State) Decision {
	// 1. 有错误 → 立即停下报告（不要带着错误继续推进）
	if s.LastError != "" {
		return Decision{
			Stop: true, Reason: StopAgentUnavailable,
			Message:    "上一个动作失败：" + s.LastError,
			NextAction: "修复错误后重试；agent 相关错误请检查连接与模型配置",
		}
	}

	// 2. 目标非法
	if s.Target < 1 || s.Target > 10 {
		return Decision{Stop: true, Reason: StopNothingToDo,
			Message: fmt.Sprintf("目标阶段非法：%d", s.Target)}
	}

	// 3. 预算检查
	if d, ok := budgetExceeded(s); ok {
		return d
	}

	// 4. agent 可用性（要跑 agent 的阶段才要求）
	if !s.AgentAvailable && needsAgent(s) {
		return Decision{
			Stop: true, Reason: StopAgentUnavailable,
			Message:    "没有可用的 agent 连接，无法继续产出/审查",
			NextAction: "agent/connect 并 session/open 后重新启动运行到里程碑",
		}
	}

	// 5. 从当前阶段开始找下一个可推进的阶段
	start := s.Current
	if start < 1 {
		start = 1
	}
	for stage := start; stage <= s.Target; stage++ {
		st := s.Stages[stage]
		if st == nil {
			continue
		}
		// 未签署阶段的依赖必须先满足——在进入阶段逻辑**之前**判定，
		// 否则会被后面的状态分支掩盖成"无事可做"（实测踩到过）。
		if st.Status != workflow.StatusSigned {
			if missing := missingDeps(s, stage); len(missing) > 0 {
				var unreachable []int
				for _, d := range missing {
					if d > s.Target {
						unreachable = append(unreachable, d)
					}
				}
				if len(unreachable) > 0 {
					return Decision{
						Stop: true, Reason: StopBlockedByDeps,
						Message: fmt.Sprintf("阶段 %d 依赖阶段 %v，但它在目标范围（≤%d）之外",
							stage, unreachable, s.Target),
						NextAction: fmt.Sprintf("把目标阶段提高到至少 %d，或先手动签署 %v",
							unreachable[0], unreachable),
					}
				}
				// 目标阶段自身缺依赖：必须报告，不能默默跳过（用户会以为跑完了）
				if stage == s.Target {
					return Decision{
						Stop: true, Reason: StopBlockedByDeps,
						Message:    fmt.Sprintf("目标阶段 %d 依赖未签署：%v", stage, missing),
						NextAction: fmt.Sprintf("先完成并签署阶段 %v", missing),
					}
				}
			}
		}
		if st.Status == workflow.StatusSigned {
			// 目标达成？
			if stage == s.Target {
				return Decision{
					Stop: true, Reason: StopTargetReached,
					Message: fmt.Sprintf("目标阶段 %d「%s」已签署，里程碑达成", stage, st.Name),
				}
			}
			continue
		}

		// 依赖未签署：这不是本阶段的问题，先回去补上游
		if missing := missingDeps(s, stage); len(missing) > 0 {
			if containsInt(missing, s.Target) {
				// 目标自己在缺依赖里——说明顺序有问题，报告
				return Decision{
					Stop: true, Reason: StopBlockedByDeps,
					Message:    fmt.Sprintf("阶段 %d 依赖未签署：%v", stage, missing),
					NextAction: fmt.Sprintf("先完成并签署阶段 %v", missing),
				}
			}
			continue // 上游会在循环更早的位置被处理
		}

		return decideForStage(s, stage, st)
	}

	// 6. 循环到头：目标未达成但已无可推进阶段
	if st := s.Stages[s.Target]; st != nil && st.Status == workflow.StatusSigned {
		return Decision{Stop: true, Reason: StopTargetReached,
			Message: fmt.Sprintf("目标阶段 %d 已签署", s.Target)}
	}
	return Decision{
		Stop: true, Reason: StopNothingToDo,
		Message:    "没有可推进的阶段",
		NextAction: "检查目标阶段是否存在、上游是否全部签署",
	}
}

// decideForStage 对单个阶段给出动作或停下原因。
func decideForStage(s State, stage int, st *workflow.Stage) Decision {
	maxRounds := s.Budget.MaxReviewRounds
	if maxRounds <= 0 {
		maxRounds = 3
	}

	switch st.Status {
	case workflow.StatusIdle:
		return Decision{
			NextStage: stage, Action: ActionStartStage,
			Message: fmt.Sprintf("开始阶段 %d「%s」", stage, st.Name),
		}

	case workflow.StatusRunning:
		// agent 回合进行中：编排器只等待，不重复启动、不计入推进数。
		return Decision{
			NextStage: stage, Action: ActionWaitTurn,
			Message: fmt.Sprintf("阶段 %d 正在产出，等待 agent 回合结束", stage),
		}

	case workflow.StatusGatable:
		return Decision{
			NextStage: stage, Action: ActionRunGate,
			Message: fmt.Sprintf("阶段 %d 产出完成，跑门禁", stage),
		}

	case workflow.StatusHalted:
		// halted 分几种：门禁失败 / 审查耗尽 / 需要人
		if st.Flags.NeedsHuman || st.HaltedReason == "review_exhausted" ||
			(st.Rounds.Review >= maxRounds && st.CurrentReview != nil && st.CurrentReview.Verdict == "fail") {
			return Decision{
				Stop: true, Reason: StopNeedsHuman,
				Message:    fmt.Sprintf("阶段 %d 需要人工裁决（审查已 %d 轮未通过）", stage, st.Rounds.Review),
				NextAction: "revise/request 带意见返工，或人工确认后推进",
			}
		}
		if st.HaltedReason == "gate_fail" || (st.CurrentGate != nil && st.CurrentGate.Overall == "fail") {
			return Decision{
				Stop: true, Reason: StopGateFail,
				Message:    fmt.Sprintf("阶段 %d 门禁未通过", stage),
				NextAction: "补齐被阻塞的产出后重试（stage/diagnose 可看具体阻塞项）",
			}
		}
		if st.HaltedReason == "cancelled" {
			// 取消是"可以重试"的：自动重启一次
			return Decision{
				NextStage: stage, Action: ActionStartStage,
				Message: fmt.Sprintf("阶段 %d 上次被取消，重试", stage),
			}
		}
		return Decision{
			Stop: true, Reason: StopNeedsHuman,
			Message:    fmt.Sprintf("阶段 %d 已暂停（原因：%s）", stage, orDefault(st.HaltedReason, "未知")),
			NextAction: "stage/diagnose 查看详情",
		}

	case workflow.StatusReviewing:
		// 有审查报告且 pass → 等签署；否则发起审查
		if st.CurrentReview != nil && st.CurrentReview.Verdict == "pass" {
			return Decision{
				Stop: true, Reason: StopNeedsSignoff,
				Message:    fmt.Sprintf("阶段 %d 审查通过，等待人工签署", stage),
				NextAction: "审阅证据卡后签署（signoff/sign）",
			}
		}
		if st.CurrentReview != nil && st.CurrentReview.Verdict == "fail" {
			if st.Rounds.Review >= maxRounds {
				return Decision{
					Stop: true, Reason: StopNeedsHuman,
					Message:    fmt.Sprintf("阶段 %d 审查 %d 轮均未通过", stage, st.Rounds.Review),
					NextAction: "revise/request 带意见返工，或人工裁决",
				}
			}
			return Decision{
				Stop: true, Reason: StopNeedsHuman,
				Message: fmt.Sprintf("阶段 %d 审查未通过（第 %d 轮），需要返工后复审",
					stage, st.Rounds.Review),
				NextAction: "revise/request 带结构化意见返工（系统会自动复审）",
			}
		}
		return Decision{
			NextStage: stage, Action: ActionRequestReview,
			Message: fmt.Sprintf("阶段 %d 还没有审查报告，发起审查", stage),
		}

	case workflow.StatusSignable:
		return Decision{
			Stop: true, Reason: StopNeedsSignoff,
			Message:    fmt.Sprintf("阶段 %d「%s」已可签署（门禁+审查均通过）", stage, st.Name),
			NextAction: "审阅证据卡后签署",
		}

	case workflow.StatusSigned:
		return Decision{NextStage: stage, Action: ActionSkipToNext,
			Message: fmt.Sprintf("阶段 %d 已签署", stage)}
	}

	return Decision{
		Stop: true, Reason: StopNeedsHuman,
		Message: fmt.Sprintf("阶段 %d 处于未知状态 %s", stage, st.Status),
	}
}

// budgetExceeded 检查预算。
func budgetExceeded(s State) (Decision, bool) {
	if s.Budget.MaxStages > 0 && s.StagesAdvanced >= s.Budget.MaxStages {
		return Decision{
			Stop: true, Reason: StopBudgetExhausted,
			Message:    fmt.Sprintf("已达阶段数上限（%d）", s.Budget.MaxStages),
			NextAction: "提高 budget.maxStages 后继续",
		}, true
	}
	if s.Budget.MaxDurationSec > 0 && s.ElapsedSec >= s.Budget.MaxDurationSec {
		return Decision{
			Stop: true, Reason: StopBudgetExhausted,
			Message:    fmt.Sprintf("已运行 %d 秒，达到时长上限", s.ElapsedSec),
			NextAction: "提高 budget.maxDurationSec 后继续",
		}, true
	}
	if s.Budget.MaxCostUSD > 0 && s.CostUSD >= s.Budget.MaxCostUSD {
		return Decision{
			Stop: true, Reason: StopBudgetExhausted,
			Message:    fmt.Sprintf("已花费 $%.2f，达到费用上限 $%.2f", s.CostUSD, s.Budget.MaxCostUSD),
			NextAction: "提高 budget.maxCostUsd 后继续（付费动作必须可见）",
		}, true
	}
	return Decision{}, false
}

// needsAgent 判断当前是否必须 agent 才能推进。
//
// 只有"剩下的都不需要 agent"（全部已签署或在等人签署）时才返回 false。
// 注意：目标范围内**一个阶段都没有**时也算需要 agent——那说明还要产出。
func needsAgent(s State) bool {
	for stage := 1; stage <= s.Target; stage++ {
		st := s.Stages[stage]
		if st == nil {
			return true // 阶段文档不存在 → 还需要产出
		}
		switch st.Status {
		case workflow.StatusSigned:
			continue // 已签署，不需要再动
		case workflow.StatusSignable:
			// 到了等人签署的点：**后面的事还不该做**，因此不需要 agent。
			return false
		}
		return true
	}
	return false
}

func missingDeps(s State, stage int) []int {
	var out []int
	for _, d := range s.Deps[stage] {
		ds := s.Stages[d]
		if ds == nil || ds.Status != workflow.StatusSigned {
			out = append(out, d)
		}
	}
	return out
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
