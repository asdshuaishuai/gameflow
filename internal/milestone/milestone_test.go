package milestone_test

import (
	"strings"
	"testing"

	"gameflow/internal/milestone"
	"gameflow/internal/workflow"
)

var deps = map[int][]int{
	1: {}, 2: {1}, 3: {2}, 4: {3}, 5: {4}, 6: {3}, 7: {6}, 8: {7}, 9: {5, 8}, 10: {9},
}

func st(id int, status workflow.Status) *workflow.Stage {
	s := workflow.NewStage(id, "阶段")
	s.Status = status
	return s
}

// allSigned 造一个 1..n 全签署的状态。
func allSigned(n int) map[int]*workflow.Stage {
	m := map[int]*workflow.Stage{}
	for i := 1; i <= n; i++ {
		m[i] = st(i, workflow.StatusSigned)
	}
	return m
}

func base(stages map[int]*workflow.Stage, target int) milestone.State {
	return milestone.State{
		Stages: stages, Target: target, Mode: milestone.ModeToMilestone,
		Deps: deps, AgentAvailable: true,
		Budget: milestone.Budget{MaxReviewRounds: 3},
	}
}

// TestTargetReached 验证目标已签署时停下并报成功。
func TestTargetReached(t *testing.T) {
	d := milestone.Decide(base(allSigned(5), 5))
	if !d.Stop || d.Reason != milestone.StopTargetReached {
		t.Fatalf("应报 target_reached: %+v", d)
	}
}

// TestStartIdleStage 验证空闲阶段会自动开始。
func TestStartIdleStage(t *testing.T) {
	stages := allSigned(1)
	stages[2] = st(2, workflow.StatusIdle)
	d := milestone.Decide(base(stages, 5))
	if d.Stop {
		t.Fatalf("不应停下: %+v", d)
	}
	if d.NextStage != 2 || d.Action != milestone.ActionStartStage {
		t.Fatalf("应开始阶段 2: %+v", d)
	}
}

// TestGatableRunsGate 验证 gatable 阶段自动跑门禁。
func TestGatableRunsGate(t *testing.T) {
	stages := allSigned(1)
	stages[2] = st(2, workflow.StatusGatable)
	d := milestone.Decide(base(stages, 5))
	if d.Stop || d.NextStage != 2 || d.Action != milestone.ActionRunGate {
		t.Fatalf("应跑门禁: %+v", d)
	}
}

// TestReviewingRequestsReview 验证 reviewing 无报告时发起审查。
func TestReviewingRequestsReview(t *testing.T) {
	stages := allSigned(1)
	stages[2] = st(2, workflow.StatusReviewing)
	d := milestone.Decide(base(stages, 5))
	if d.Stop || d.Action != milestone.ActionRequestReview {
		t.Fatalf("应发起审查: %+v", d)
	}
}

// TestSignableStopsForSignoff 是核心语义：签署是人的动作，必须停下。
func TestSignableStopsForSignoff(t *testing.T) {
	stages := allSigned(1)
	s := st(2, workflow.StatusSignable)
	stages[2] = s
	d := milestone.Decide(base(stages, 5))
	if !d.Stop || d.Reason != milestone.StopNeedsSignoff {
		t.Fatalf("signable 必须停下等人签署: %+v", d)
	}
	if !strings.Contains(d.NextAction, "签署") {
		t.Errorf("应提示签署: %q", d.NextAction)
	}
}

// TestReviewPassStopsForSignoff 验证审查通过后停下等人签署。
func TestReviewPassStopsForSignoff(t *testing.T) {
	stages := allSigned(1)
	s := st(2, workflow.StatusReviewing)
	s.Rounds.Review = 1
	s.CurrentReview = &workflow.ReviewRef{Round: 1, Verdict: "pass"}
	stages[2] = s
	d := milestone.Decide(base(stages, 5))
	if !d.Stop || d.Reason != milestone.StopNeedsSignoff {
		t.Fatalf("审查通过应停下等签署: %+v", d)
	}
}

// TestReviewExhaustedNeedsHuman 验证审查轮次耗尽升级人工。
func TestReviewExhaustedNeedsHuman(t *testing.T) {
	stages := allSigned(1)
	s := st(2, workflow.StatusHalted)
	s.Rounds.Review = 3
	s.Flags.NeedsHuman = true
	s.CurrentReview = &workflow.ReviewRef{Round: 3, Verdict: "fail"}
	stages[2] = s
	d := milestone.Decide(base(stages, 5))
	if !d.Stop || d.Reason != milestone.StopNeedsHuman {
		t.Fatalf("轮次耗尽应升级人工: %+v", d)
	}
}

// TestGateFailStops 验证门禁失败停下并给可执行建议。
func TestGateFailStops(t *testing.T) {
	stages := allSigned(1)
	s := st(2, workflow.StatusHalted)
	s.HaltedReason = "gate_fail"
	stages[2] = s
	d := milestone.Decide(base(stages, 5))
	if !d.Stop || d.Reason != milestone.StopGateFail {
		t.Fatalf("门禁失败应停下: %+v", d)
	}
	if !strings.Contains(d.NextAction, "diagnose") {
		t.Errorf("建议应指向诊断: %q", d.NextAction)
	}
}

// TestCancelledRetriesAutomatically 验证"取消"是可重试的，不该升级人工。
func TestCancelledRetriesAutomatically(t *testing.T) {
	stages := allSigned(1)
	s := st(2, workflow.StatusHalted)
	s.HaltedReason = "cancelled"
	stages[2] = s
	d := milestone.Decide(base(stages, 5))
	if d.Stop {
		t.Fatalf("取消应自动重试而非停下: %+v", d)
	}
	if d.Action != milestone.ActionStartStage {
		t.Fatalf("应重试开始: %+v", d)
	}
}

// TestBudgetStages 验证阶段数预算。
func TestBudgetStages(t *testing.T) {
	s := base(allSigned(0), 5)
	s.Budget.MaxStages = 2
	s.StagesAdvanced = 2
	d := milestone.Decide(s)
	if !d.Stop || d.Reason != milestone.StopBudgetExhausted {
		t.Fatalf("应报预算耗尽: %+v", d)
	}
}

// TestBudgetCost 验证费用预算（付费动作必须可见）。
func TestBudgetCost(t *testing.T) {
	s := base(allSigned(0), 5)
	s.Budget.MaxCostUSD = 1.0
	s.CostUSD = 1.5
	d := milestone.Decide(s)
	if !d.Stop || d.Reason != milestone.StopBudgetExhausted {
		t.Fatalf("应报费用超限: %+v", d)
	}
	if !strings.Contains(d.Message, "$") {
		t.Errorf("应显示金额: %q", d.Message)
	}
}

// TestBudgetDuration 验证时长预算。
func TestBudgetDuration(t *testing.T) {
	s := base(allSigned(0), 5)
	s.Budget.MaxDurationSec = 60
	s.ElapsedSec = 61
	d := milestone.Decide(s)
	if !d.Stop || d.Reason != milestone.StopBudgetExhausted {
		t.Fatalf("应报时长超限: %+v", d)
	}
}

// TestAgentUnavailable 验证 agent 不可用时停下（而不是空转）。
func TestAgentUnavailable(t *testing.T) {
	s := base(allSigned(0), 5)
	s.AgentAvailable = false
	d := milestone.Decide(s)
	if !d.Stop || d.Reason != milestone.StopAgentUnavailable {
		t.Fatalf("无 agent 应停下: %+v", d)
	}
}

// TestAgentNotNeededForSignoff 验证只剩签署时不需要 agent。
func TestAgentNotNeededForSignoff(t *testing.T) {
	stages := allSigned(1)
	stages[2] = st(2, workflow.StatusSignable)
	s := base(stages, 5)
	s.AgentAvailable = false
	d := milestone.Decide(s)
	if d.Reason != milestone.StopNeedsSignoff {
		t.Fatalf("应报等人签署而非 agent 不可用: %+v", d)
	}
}

// TestLastErrorStops 验证带着错误不该继续推进。
func TestLastErrorStops(t *testing.T) {
	s := base(allSigned(0), 5)
	s.LastError = "prompt failed"
	d := milestone.Decide(s)
	if !d.Stop || d.Reason != milestone.StopAgentUnavailable {
		t.Fatalf("有错误应停下: %+v", d)
	}
}

// TestMissingDepsReported 验证目标自身依赖未满足时报告。
func TestMissingDepsReported(t *testing.T) {
	stages := allSigned(1)
	stages[4] = st(4, workflow.StatusIdle)
	// 目标 4 依赖 3，但 3 未签署
	s := base(stages, 4)
	s.Current = 4
	d := milestone.Decide(s)
	if !d.Stop || d.Reason != milestone.StopBlockedByDeps {
		t.Fatalf("目标依赖未满足应停下: %+v", d)
	}
	if !strings.Contains(d.Message, "3") {
		t.Errorf("应指出缺阶段 3: %q", d.Message)
	}
}

// TestDeterministic 验证同输入同决策（可回放）。
func TestDeterministic(t *testing.T) {
	stages := allSigned(1)
	stages[2] = st(2, workflow.StatusIdle)
	s := base(stages, 5)
	a, b := milestone.Decide(s), milestone.Decide(s)
	if a != b {
		t.Fatalf("决策应确定性: %+v vs %+v", a, b)
	}
}

// TestSkipSignedStages 验证已签署阶段被跳过，继续找下一个。
func TestSkipSignedStages(t *testing.T) {
	stages := allSigned(3)
	stages[4] = st(4, workflow.StatusIdle)
	d := milestone.Decide(base(stages, 5))
	if d.NextStage != 4 {
		t.Fatalf("应跳到阶段 4: %+v", d)
	}
}

// TestInvalidTarget 验证非法目标。
func TestInvalidTarget(t *testing.T) {
	s := base(allSigned(0), 11)
	d := milestone.Decide(s)
	if !d.Stop {
		t.Fatalf("非法目标应停下: %+v", d)
	}
}

// TestRunningStageReturnsWaitNotStart 是预算计数缺陷的回归守卫。
//
// 实测发现的缺陷：阶段处于 running（agent 回合进行中）时，编排器返回
// ActionStartStage 并被计入"推进步数"，导致 maxStages=6 时 6 次全是
// "等待同一个阶段"，一个阶段都没往前推就把预算耗光了。
//
// 修正：等待必须是与"推进"区分的独立动作。
func TestRunningStageReturnsWaitNotStart(t *testing.T) {
	stages := allSigned(0)
	stages[1] = st(1, workflow.StatusRunning)
	d := milestone.Decide(base(stages, 5))

	if d.Stop {
		t.Fatalf("agent 回合进行中不应停下: %+v", d)
	}
	if d.Action == milestone.ActionStartStage {
		t.Fatalf("running 阶段不应返回 start_stage（会重复启动并错误计入推进数）: %+v", d)
	}
	if d.Action != milestone.ActionWaitTurn {
		t.Fatalf("running 阶段应返回 wait_turn，实际 %q", d.Action)
	}
}

// TestWaitActionsNeverCountAsAdvance 验证所有"等待"类动作都不算推进。
//
// 这些动作的共同点：不改变阶段状态，只表示"编排器在旁边看着"。
func TestWaitActionsNeverCountAsAdvance(t *testing.T) {
	waitActions := []milestone.Action{
		milestone.ActionWaitTurn,
		milestone.ActionWaitSignoff,
		milestone.ActionWaitHuman,
	}
	// 动作常量必须互不相同（否则无法区分）
	seen := map[milestone.Action]bool{}
	for _, a := range waitActions {
		if seen[a] {
			t.Errorf("等待类动作重复: %q", a)
		}
		seen[a] = true
		if a == milestone.ActionStartStage || a == milestone.ActionRunGate {
			t.Errorf("%q 不是等待类动作", a)
		}
	}
}

// TestDecideNeverPanicsOnSparseState 是主动防御：State 里的 Stages map
// 可能缺项（阶段文档还没创建），Decide 不允许 panic。
//
// 起因（第 68 轮）：一处 nil 解引用让整个 Core 进程 SIGSEGV，
// 表象伪装成"测试超时/数据竞争"，排查花了 3 轮。
// 与其等下一次崩溃，不如穷举稀疏状态的组合。
func TestDecideNeverPanicsOnSparseState(t *testing.T) {
	statuses := []workflow.Status{
		workflow.StatusIdle, workflow.StatusRunning, workflow.StatusGatable,
		workflow.StatusReviewing, workflow.StatusSignable,
		workflow.StatusSigned, workflow.StatusHalted,
	}
	// 掩码控制：哪些阶段存在、指针字段是否为 nil
	for target := 1; target <= 10; target++ {
		for present := 0; present < 4; present++ {
			for _, status := range statuses {
				for _, withGate := range []bool{false, true} {
					for _, withReview := range []bool{false, true} {
						func() {
							defer func() {
								if p := recover(); p != nil {
									t.Fatalf("target=%d present=%d status=%s gate=%v review=%v 时 panic: %v",
										target, present, status, withGate, withReview, p)
								}
							}()
							stages := map[int]*workflow.Stage{}
							// 只放一部分阶段，其余留空（模拟"还没创建"）
							for s := 1; s <= target; s++ {
								if (s+present)%3 == 0 {
									continue
								}
								st := workflow.NewStage(s, "阶段")
								st.Status = status
								st.Rounds.Review = 1
								if withGate {
									st.CurrentGate = &workflow.GateRef{Overall: "pass", Revision: 1}
								}
								if withReview {
									st.CurrentReview = &workflow.ReviewRef{Verdict: "fail", Round: 1}
								}
								stages[s] = st
							}
							_ = milestone.Decide(milestone.State{
								Target: target, Stages: stages,
								Budget: milestone.Budget{MaxStages: 5, MaxReviewRounds: 3},
							})
						}()
					}
				}
			}
		}
	}
}
