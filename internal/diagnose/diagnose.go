// Package diagnose 回答一个运维中最常问的问题：
// **"这个阶段为什么动不了？"**
//
// 起因是真实故障：阶段在真实项目上卡住，排查时要分别去看
// 依赖是否签署、门禁是否通过、审查是否完成、视觉评分卡是否齐、
// agent 是否可用、是否有 stale/pause —— 六处分散的线索。
// 这个包把它们汇总成一份可读的诊断，并给出"下一步该做什么"。
//
// 设计原则：
//   - 只读：诊断绝不修改任何状态（否则"看一看"就改变了现场）
//   - 穷举：一次列出**所有**阻塞原因，而不是遇到第一个就返回
//   - 可执行：每条阻塞都带 `NextAction`，指到具体命令或操作
package diagnose

import (
	"fmt"
	"sort"
	"strings"

	"gameflow/internal/vision"
	"gameflow/internal/workflow"
)

// Severity 表示一条发现的严重程度。
type Severity string

const (
	// SevBlocker 让阶段无法前进。
	SevBlocker Severity = "blocker"
	// SevWarning 不阻塞但需要注意（如 stale、待确认警告）。
	SevWarning Severity = "warning"
	// SevInfo 只是信息。
	SevInfo Severity = "info"
)

// Finding 是一条诊断发现。
type Finding struct {
	Code     string   `json:"code"`
	Severity Severity `json:"severity"`
	Summary  string   `json:"summary"`
	Detail   string   `json:"detail,omitempty"`
	// NextAction 是建议的下一步（具体到命令或界面操作）。
	NextAction string `json:"nextAction,omitempty"`
}

// StageReport 是单个阶段的诊断。
type StageReport struct {
	Stage    int       `json:"stage"`
	Name     string    `json:"name"`
	Status   string    `json:"status"`
	Findings []Finding `json:"findings"`
	// Blocked 为真表示当前有任何 blocker。
	Blocked bool `json:"blocked"`
	// NextStep 是"接下来最该做的一件事"（取第一条 blocker 的建议）。
	NextStep string `json:"nextStep,omitempty"`
}

// Input 是诊断所需的、已从各子系统读出的快照。
//
// 刻意做成纯数据结构而不是接口：这样诊断逻辑可以完整单测，
// 不需要真实文件系统或 agent。
type Input struct {
	Stage *workflow.Stage
	// Deps 是硬依赖阶段的当前状态（空缺表示不存在）。
	Deps map[int]*workflow.Stage
	// DependsOn 是本阶段依赖的阶段号（有序）。
	DependsOn []int

	// 门禁
	GateOverall  string
	GateBlocking []string
	GateWarnings []string

	// 审查
	ReviewVerdict   string
	ReviewRound     int
	ReviewExists    bool
	ReviewWarnings  []string
	MaxReviewRounds int
	// AcknowledgedWarnings 是签署时已确认的警告（仅 signable 阶段有意义）。
	AcknowledgedWarnings []string

	// 视觉（仅当阶段声明了 L2 检查项时非空）
	VisionCheckIDs []string
	VisionCards    map[string]*vision.Scorecard

	// LastAgentError 是最近一次 agent 回合的错误（若为空表示没出错）。
	// 这一项极其重要：agent 账户额度耗尽 / 模型不可用 / 网络问题
	// 在底层都表现为"回合出错"，但处理方式完全不同。
	LastAgentError string

	// 编排环境
	EngineAdapterAvailable bool
	EngineDeferred         bool
	AgentAvailable         bool
	// ToolsBinOK 表示 MCP 工具可执行文件可用。
	ToolsBinOK bool

	// 引擎（阶段 9/10）
	EngineID string
}

// Analyze 生成单阶段诊断。
func Analyze(in Input) StageReport {
	rep := StageReport{Stage: in.Stage.ID, Name: in.Stage.Name, Status: string(in.Stage.Status)}

	add := func(f Finding) { rep.Findings = append(rep.Findings, f) }

	// —— 1. 依赖门岗 ——
	var missingDeps []int
	for _, d := range in.DependsOn {
		dep := in.Deps[d]
		if dep == nil || dep.Status != workflow.StatusSigned {
			missingDeps = append(missingDeps, d)
		}
	}
	if len(missingDeps) > 0 {
		add(Finding{
			Code: "deps.unsigned", Severity: SevBlocker,
			Summary:    fmt.Sprintf("上游阶段未签署：%v", missingDeps),
			Detail:     "依赖门岗在启动/推进阶段时会拦截",
			NextAction: fmt.Sprintf("先完成并签署阶段 %v", missingDeps),
		})
	}

	// —— 2. 阶段自身状态 ——
	switch in.Stage.Status {
	case workflow.StatusIdle:
		add(Finding{
			Code: "stage.not_started", Severity: SevBlocker,
			Summary:    "阶段尚未开始",
			NextAction: "session/prompt 或 stage/apply START（会自动进入 running）",
		})
	case workflow.StatusHalted:
		add(Finding{
			Code: "stage.halted", Severity: SevBlocker,
			Summary:    fmt.Sprintf("阶段已暂停（原因：%s）", orDefault(in.Stage.HaltedReason, "未知")),
			Detail:     haltedHint(in.Stage.HaltedReason),
			NextAction: haltedAction(in.Stage.HaltedReason),
		})
	case workflow.StatusGatable:
		add(Finding{
			Code: "stage.gatable", Severity: SevInfo,
			Summary:    "已产出，等待门禁求值",
			NextAction: "gate/run（会自动推进到 reviewing 或 halted）",
		})
	}

	// —— 3. stale / pause 标记 ——
	if in.Stage.Flags.Stale {
		add(Finding{
			Code: "stage.stale", Severity: SevWarning,
			Summary:    "阶段被标记为陈旧（上游产出变更）",
			Detail:     "需要复核产出后重新跑门禁与审查",
			NextAction: "gate/run（会顺带清除 stale）或先检查上游变更",
		})
	}
	if in.Stage.Flags.Paused {
		add(Finding{
			Code: "stage.paused", Severity: SevBlocker,
			Summary:    "阶段被暂停",
			NextAction: "stage/apply RESUME",
		})
	}
	if in.Stage.Flags.NeedsHuman {
		add(Finding{
			Code: "stage.needs_human", Severity: SevWarning,
			Summary:    "编排器判定需要人工介入（审查轮次耗尽或反复失败）",
			NextAction: "审阅证据后签署，或带意见返工（revise/request）",
		})
	}

	// —— 4. 门禁 ——
	switch in.GateOverall {
	case "":
		if in.Stage.Status != workflow.StatusIdle {
			add(Finding{Code: "gate.missing", Severity: SevBlocker,
				Summary: "还没有门禁报告", NextAction: "gate/run"})
		}
	case "error":
		add(Finding{
			Code: "gate.error", Severity: SevBlocker,
			Summary:    "门禁求值出错（不是产出不合格，而是无法判定）",
			Detail:     joinLimited(in.GateBlocking, "、"),
			NextAction: "查看门禁报告详情；若是 L2 缺评分卡，提交视觉评分卡或配置视觉 agent",
		})
	case "fail":
		add(Finding{
			Code: "gate.fail", Severity: SevBlocker,
			Summary:    fmt.Sprintf("门禁未通过，阻塞项：%s", joinLimited(in.GateBlocking, "、")),
			NextAction: "补齐被阻塞的产出，然后重跑 gate/run",
		})
	case "pass":
		// 通过不报
	}

	// —— 5. 视觉（L2）——
	if len(in.VisionCheckIDs) > 0 {
		var missing []string
		var failed []string
		for _, id := range in.VisionCheckIDs {
			card := in.VisionCards[id]
			if card == nil {
				missing = append(missing, id)
				continue
			}
			if card.Verdict != vision.VerdictPass {
				failed = append(failed, id)
			}
		}
		if len(missing) > 0 {
			add(Finding{
				Code: "vision.missing_cards", Severity: SevBlocker,
				Summary:    fmt.Sprintf("缺少视觉评分卡：%s", joinLimited(missing, "、")),
				Detail:     "L2 检查要求由看过图的人/模型给出结论；缺卡时门禁判 error，不能签署",
				NextAction: "vision/request 发起视觉评审，或 vision/submit 人工提交评分卡",
			})
		}
		if len(failed) > 0 {
			add(Finding{
				Code: "vision.failed", Severity: SevBlocker,
				Summary:    fmt.Sprintf("视觉验收未通过：%s", joinLimited(failed, "、")),
				NextAction: "按评分卡里的 P0/P1 异常修产出，然后重新做视觉验收",
			})
		}
		if len(missing) == 0 && len(failed) == 0 {
			add(Finding{Code: "vision.ok", Severity: SevInfo,
				Summary: fmt.Sprintf("%d 个视觉检查项均已通过", len(in.VisionCheckIDs))})
		}
	}

	// —— 6. 审查 ——
	// 注意：halted 也必须检查审查状态——审查轮次耗尽导致的 halted
	// 恰恰是最需要说清楚"卡在审查上"的场景（实测漏掉过）。
	if in.Stage.Status == workflow.StatusReviewing || in.Stage.Status == workflow.StatusSignable ||
		in.Stage.Status == workflow.StatusSigned || in.Stage.Status == workflow.StatusHalted {
		switch {
		case !in.ReviewExists:
			add(Finding{
				Code: "review.missing", Severity: SevBlocker,
				Summary:    "还没有审查报告",
				NextAction: "review/request 发起独立审查",
			})
		case in.ReviewVerdict == "fail":
			max := in.MaxReviewRounds
			if max <= 0 {
				max = 3
			}
			if in.ReviewRound >= max {
				add(Finding{
					Code: "review.exhausted", Severity: SevBlocker,
					Summary:    fmt.Sprintf("审查连续未通过，轮次已耗尽（%d/%d）", in.ReviewRound, max),
					NextAction: "人工裁决：带意见返工（revise/request），或确认后强制推进",
				})
			} else {
				add(Finding{
					Code: "review.failed", Severity: SevBlocker,
					Summary:    fmt.Sprintf("审查未通过（第 %d 轮）", in.ReviewRound),
					NextAction: "带意见返工：revise/request（会附上结构化审查意见）",
				})
			}
		}
	}

	// —— 7. 签署阶段 ——
	if in.Stage.Status == workflow.StatusSignable {
		var unacked []string
		for _, w := range in.ReviewWarnings {
			if !contains(in.AcknowledgedWarnings, w) {
				unacked = append(unacked, w)
			}
		}
		if len(unacked) > 0 {
			add(Finding{
				Code: "signoff.warnings_unacked", Severity: SevBlocker,
				Summary:    fmt.Sprintf("%d 条审查警告未逐条确认", len(unacked)),
				Detail:     "canSign 要求逐条确认警告（G 条款），不能一键全确认",
				NextAction: "在证据卡逐条勾选警告，或 signoff/sign 的 acknowledgedWarnings 全部列出",
			})
		}
	}

	// —— 8. 编排环境 ——
	if !in.AgentAvailable && (in.Stage.Status == workflow.StatusIdle ||
		in.Stage.Status == workflow.StatusRunning || in.Stage.Status == workflow.StatusReviewing) {
		add(Finding{
			Code: "env.no_agent", Severity: SevBlocker,
			Summary:    "没有可用的 agent 连接",
			Detail:     "产出与审查都依赖 agent；视觉验收可走人工兜底，但产出/审查不行",
			NextAction: "agent/connect 并 session/open；或人工补产出后走 gate/run",
		})
	}
	if in.LastAgentError != "" {
		kind, action := classifyAgentError(in.LastAgentError)
		add(Finding{
			Code: "agent.error", Severity: SevBlocker,
			Summary:    "agent 回合出错：" + firstLineOf(in.LastAgentError),
			Detail:     kind,
			NextAction: action,
		})
	}
	if !in.ToolsBinOK {
		add(Finding{
			Code: "env.no_tools", Severity: SevWarning,
			Summary:    "未配置 MCP 工具可执行文件（--tools-bin）",
			Detail:     "agent 将无法调用 gameflow_* 工具自检门禁、读阶段、提交审查",
			NextAction: "启动 Core 时传 --tools-bin",
		})
	}
	if in.EngineDeferred {
		add(Finding{
			Code: "env.engine_deferred", Severity: SevWarning,
			Summary:    fmt.Sprintf("引擎 %q 暂缓适配", in.EngineID),
			Detail:     "阶段 9/10 的构建与回放检查会返回 ErrDeferred",
			NextAction: "改用 phaser 或 melonjs（docs/02 §4.4）",
		})
	}

	// 排序：blocker 在前；同级别按 code 稳定排序
	order := map[Severity]int{SevBlocker: 0, SevWarning: 1, SevInfo: 2}
	sort.SliceStable(rep.Findings, func(i, j int) bool {
		if order[rep.Findings[i].Severity] != order[rep.Findings[j].Severity] {
			return order[rep.Findings[i].Severity] < order[rep.Findings[j].Severity]
		}
		return rep.Findings[i].Code < rep.Findings[j].Code
	})

	for _, f := range rep.Findings {
		if f.Severity == SevBlocker {
			rep.Blocked = true
			if rep.NextStep == "" && f.NextAction != "" {
				rep.NextStep = f.NextAction
			}
		}
	}
	return rep
}

// —— 小工具 ——

func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func joinLimited(items []string, sep string) string {
	const max = 3
	if len(items) <= max {
		return strings.Join(items, sep)
	}
	return strings.Join(items[:max], sep) + fmt.Sprintf(" 等 %d 项", len(items))
}

func haltedHint(reason string) string {
	switch reason {
	case "gate_fail":
		return "门禁未通过导致暂停"
	case "review_exhausted":
		return "审查轮次耗尽导致暂停"
	case "cancelled":
		return "agent 回合被取消导致暂停（常见于进程中断/超时）"
	case "needs_human":
		return "编排器请求人工介入"
	}
	return ""
}

func haltedAction(reason string) string {
	switch reason {
	case "gate_fail":
		return "修产出后 stage/apply START 重试（会重新跑门禁）"
	case "review_exhausted":
		return "人工裁决：revise/request 带意见返工，或接受现状强制推进"
	case "cancelled":
		return "stage/apply START 重试；若是超时导致，需要给 agent 更长的时间"
	}
	return "stage/apply START 重试"
}

// 保留：审查报告类型的引用（诊断输入只用到 verdict/warnings，但保持包依赖清晰）。

// classifyAgentError 把底层错误归类成可操作的提示。
//
// 真实教训：账户额度耗尽时，Claude Code 报的是
// "unrecognized_model"，看起来像模型配置错误，实际是 rate_limit。
// 如果诊断只说"agent 出错"，排查会走很多弯路。
func classifyAgentError(msg string) (kind, action string) {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "rate_limit") || strings.Contains(lower, "用量上限") ||
		strings.Contains(lower, "quota") || strings.Contains(lower, "insufficient"):
		return "账户额度或配额耗尽（底层常被包装成 unrecognized_model，容易误判）",
			"充值/升级 Token 计划，或换用其他可用的 agent；这不是代码或配置问题"
	case strings.Contains(lower, "unrecognized_model") || strings.Contains(lower, "model not found"):
		return "模型不可用",
			"检查 agent 配置里的模型名是否与端点实际提供的型号一致"
	case strings.Contains(lower, "unauthorized") || strings.Contains(lower, "401") ||
		strings.Contains(lower, "invalid api key"):
		return "鉴权失败",
			"检查 API key / 登录状态"
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline"):
		return "请求超时",
			"检查网络；必要时放宽超时或换用更快的模型"
	case strings.Contains(lower, "network") || strings.Contains(lower, "connection"):
		return "网络不可达",
			"检查网络与代理设置"
	}
	return "未归类的 agent 错误", "查看 agent 的标准错误输出（stderr）获取详情"
}

// firstLineOf 取错误信息的第一行（避免整段堆栈塞进摘要）。
func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}
