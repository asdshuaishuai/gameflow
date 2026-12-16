package diagnose_test

import (
	"strings"
	"testing"

	"gameflow/internal/diagnose"
	"gameflow/internal/vision"
	"gameflow/internal/workflow"
)

func stage(id int, status workflow.Status) *workflow.Stage {
	s := workflow.NewStage(id, "阶段")
	s.Status = status
	return s
}

func hasCode(rep diagnose.StageReport, code string) bool {
	for _, f := range rep.Findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

func codes(rep diagnose.StageReport) []string {
	out := make([]string, 0, len(rep.Findings))
	for _, f := range rep.Findings {
		out = append(out, f.Code)
	}
	return out
}

// TestDepUnsignedBlocks 验证上游未签署是 blocker 且给出可执行建议。
func TestDepUnsignedBlocks(t *testing.T) {
	in := diagnose.Input{
		Stage:          stage(5, workflow.StatusIdle),
		DependsOn:      []int{4},
		Deps:           map[int]*workflow.Stage{4: stage(4, workflow.StatusReviewing)},
		AgentAvailable: true, ToolsBinOK: true,
	}
	rep := diagnose.Analyze(in)
	if !rep.Blocked {
		t.Fatal("上游未签署应为 blocked")
	}
	if !hasCode(rep, "deps.unsigned") {
		t.Fatalf("应报告 deps.unsigned: %v", codes(rep))
	}
	if !strings.Contains(rep.NextStep, "阶段 [4]") {
		t.Errorf("NextStep 应指出缺哪个阶段: %q", rep.NextStep)
	}
}

// TestAllDepsSignedNoDepFinding 验证依赖齐备时不误报。
func TestAllDepsSignedNoDepFinding(t *testing.T) {
	in := diagnose.Input{
		Stage:          stage(5, workflow.StatusGatable),
		DependsOn:      []int{4},
		Deps:           map[int]*workflow.Stage{4: stage(4, workflow.StatusSigned)},
		GateOverall:    "pass",
		AgentAvailable: true, ToolsBinOK: true,
	}
	rep := diagnose.Analyze(in)
	if hasCode(rep, "deps.unsigned") {
		t.Fatalf("依赖已签署不应报 deps.unsigned: %v", codes(rep))
	}
	if rep.Blocked {
		t.Fatalf("gatable + 门禁 pass 不应 blocked: %v", codes(rep))
	}
}

// TestVisionMissingCards 是真实故障场景：L2 缺评分卡导致门禁 error、无法签署。
func TestVisionMissingCards(t *testing.T) {
	in := diagnose.Input{
		Stage:          stage(6, workflow.StatusHalted),
		GateOverall:    "error",
		GateBlocking:   []string{"s6.silhouette"},
		VisionCheckIDs: []string{"s6.silhouette"},
		VisionCards:    map[string]*vision.Scorecard{},
		AgentAvailable: true, ToolsBinOK: true,
	}
	rep := diagnose.Analyze(in)
	if !hasCode(rep, "vision.missing_cards") {
		t.Fatalf("应报告缺评分卡: %v", codes(rep))
	}
	if !hasCode(rep, "gate.error") {
		t.Fatalf("应报告门禁 error: %v", codes(rep))
	}
	// 建议里必须提到人工兜底路径
	var action string
	for _, f := range rep.Findings {
		if f.Code == "vision.missing_cards" {
			action = f.NextAction
		}
	}
	if !strings.Contains(action, "vision/submit") {
		t.Errorf("建议应包含人工提交路径: %q", action)
	}
}

// TestVisionFailed 验证视觉未通过的报告。
func TestVisionFailed(t *testing.T) {
	in := diagnose.Input{
		Stage:          stage(6, workflow.StatusGatable),
		GateOverall:    "fail",
		VisionCheckIDs: []string{"s6.silhouette"},
		VisionCards: map[string]*vision.Scorecard{
			"s6.silhouette": {CheckID: "s6.silhouette", Verdict: vision.VerdictFail},
		},
		AgentAvailable: true, ToolsBinOK: true,
	}
	rep := diagnose.Analyze(in)
	if !hasCode(rep, "vision.failed") {
		t.Fatalf("应报告 vision.failed: %v", codes(rep))
	}
}

// TestReviewMissing 验证 reviewing 阶段缺审查报告。
func TestReviewMissing(t *testing.T) {
	in := diagnose.Input{
		Stage:       stage(6, workflow.StatusReviewing),
		GateOverall: "pass", ReviewExists: false,
		AgentAvailable: true, ToolsBinOK: true,
	}
	rep := diagnose.Analyze(in)
	if !hasCode(rep, "review.missing") {
		t.Fatalf("应报告缺审查: %v", codes(rep))
	}
	if !strings.Contains(rep.NextStep, "review/request") {
		t.Errorf("NextStep 应指向 review/request: %q", rep.NextStep)
	}
}

// TestReviewFailedAndExhausted 验证审查失败与轮次耗尽给不同建议。
func TestReviewFailedAndExhausted(t *testing.T) {
	base := diagnose.Input{
		Stage:       stage(6, workflow.StatusHalted),
		GateOverall: "pass", ReviewExists: true, ReviewVerdict: "fail",
		MaxReviewRounds: 3, AgentAvailable: true, ToolsBinOK: true,
	}
	base.ReviewRound = 1
	rep := diagnose.Analyze(base)
	if !hasCode(rep, "review.failed") {
		t.Fatalf("第 1 轮失败应报 review.failed: %v", codes(rep))
	}

	base.ReviewRound = 3
	rep2 := diagnose.Analyze(base)
	if !hasCode(rep2, "review.exhausted") {
		t.Fatalf("轮次耗尽应报 review.exhausted: %v", codes(rep2))
	}
	if !strings.Contains(rep2.NextStep, "人工裁决") {
		t.Errorf("轮次耗尽的建议应指向人工裁决: %q", rep2.NextStep)
	}
}

// TestSignoffWarningsUnacked 验证 signable 阶段未确认警告是 blocker。
func TestSignoffWarningsUnacked(t *testing.T) {
	in := diagnose.Input{
		Stage:       stage(5, workflow.StatusSignable),
		GateOverall: "pass", ReviewExists: true, ReviewVerdict: "pass",
		ReviewWarnings:       []string{"W1", "W2"},
		AcknowledgedWarnings: []string{"W1"},
		AgentAvailable:       true, ToolsBinOK: true,
	}
	rep := diagnose.Analyze(in)
	if !hasCode(rep, "signoff.warnings_unacked") {
		t.Fatalf("未确认警告应报 blocker: %v", codes(rep))
	}

	in.AcknowledgedWarnings = []string{"W1", "W2"}
	rep2 := diagnose.Analyze(in)
	if hasCode(rep2, "signoff.warnings_unacked") {
		t.Fatalf("全部确认后不应再报: %v", codes(rep2))
	}
}

// TestEnvNoAgent 验证 agent 不可用被如实报告。
func TestEnvNoAgent(t *testing.T) {
	in := diagnose.Input{
		Stage:       stage(6, workflow.StatusReviewing),
		GateOverall: "pass", ReviewExists: false,
		AgentAvailable: false, ToolsBinOK: true,
	}
	rep := diagnose.Analyze(in)
	if !hasCode(rep, "env.no_agent") {
		t.Fatalf("应报告无 agent: %v", codes(rep))
	}
}

// TestStaleAndPaused 验证 stale/paused 标记。
func TestStaleAndPaused(t *testing.T) {
	s := stage(5, workflow.StatusRunning)
	s.Flags.Stale = true
	s.Flags.Paused = true
	in := diagnose.Input{Stage: s, AgentAvailable: true, ToolsBinOK: true}
	rep := diagnose.Analyze(in)
	if !hasCode(rep, "stage.stale") || !hasCode(rep, "stage.paused") {
		t.Fatalf("应报告 stale 与 paused: %v", codes(rep))
	}
}

// TestExhaustiveNotShortCircuit 是核心设计约束：
// 诊断必须一次列出**所有**阻塞原因，而不是遇到第一个就停。
func TestExhaustiveNotShortCircuit(t *testing.T) {
	in := diagnose.Input{
		Stage:          stage(9, workflow.StatusIdle),
		DependsOn:      []int{8},
		Deps:           map[int]*workflow.Stage{8: stage(8, workflow.StatusIdle)},
		VisionCheckIDs: []string{"s9.scene.layers"},
		VisionCards:    map[string]*vision.Scorecard{},
		AgentAvailable: false, ToolsBinOK: false,
	}
	rep := diagnose.Analyze(in)
	for _, want := range []string{"deps.unsigned", "stage.not_started", "vision.missing_cards", "env.no_agent", "env.no_tools"} {
		if !hasCode(rep, want) {
			t.Errorf("应同时报告 %s，实际: %v", want, codes(rep))
		}
	}
}

// TestBlockersSortedFirst 验证 blocker 排在 warning/info 之前。
func TestBlockersSortedFirst(t *testing.T) {
	s := stage(5, workflow.StatusRunning)
	s.Flags.Stale = true
	in := diagnose.Input{
		Stage: s, DependsOn: []int{4},
		Deps:        map[int]*workflow.Stage{4: stage(4, workflow.StatusIdle)},
		GateOverall: "pass", AgentAvailable: true, ToolsBinOK: true,
	}
	rep := diagnose.Analyze(in)
	if len(rep.Findings) < 2 {
		t.Fatal("应有多个发现")
	}
	if rep.Findings[0].Severity != diagnose.SevBlocker {
		t.Fatalf("第一条应为 blocker，实际 %s (%s)", rep.Findings[0].Severity, rep.Findings[0].Code)
	}
}

// TestHaltedReasons 验证不同 halted 原因给不同建议。
func TestHaltedReasons(t *testing.T) {
	for reason, wantWord := range map[string]string{
		"gate_fail":        "门禁",
		"review_exhausted": "人工裁决",
		"cancelled":        "重试",
	} {
		s := stage(5, workflow.StatusHalted)
		s.HaltedReason = reason
		in := diagnose.Input{Stage: s, GateOverall: "pass", AgentAvailable: true, ToolsBinOK: true}
		rep := diagnose.Analyze(in)
		var action string
		for _, f := range rep.Findings {
			if f.Code == "stage.halted" {
				action = f.NextAction
			}
		}
		if !strings.Contains(action, wantWord) {
			t.Errorf("halted=%s 的建议应含 %q，实际 %q", reason, wantWord, action)
		}
	}
}

// TestClassifyAgentErrorRateLimit 是真实故障的回归守卫。
//
// 2026-12 实测：Minimax 账户 Token Plan 耗尽时，Claude Code 报的是
// "unrecognized_model"，看起来像模型名写错，实际 HTTP 层是 429 rate_limit。
// 如果诊断只说"agent 出错"，排查会走很多弯路（本人就走了）。
func TestClassifyAgentErrorRateLimit(t *testing.T) {
	cases := []struct {
		msg      string
		wantKind string
	}{
		{"rate_limit_error: 已达到 Token Plan 用量上限", "额度"},
		{`{"type":"error","error":{"type":"rate_limit_error","message":"已达到 Token Plan 用量上限"}}`, "额度"},
		{"quota exceeded", "额度"},
		{"unrecognized_model", "模型不可用"},
		{"401 unauthorized", "鉴权"},
		{"context deadline exceeded", "超时"},
	}
	for _, c := range cases {
		in := diagnose.Input{
			Stage:          stage(5, workflow.StatusRunning),
			GateOverall:    "pass",
			AgentAvailable: true, ToolsBinOK: true,
			LastAgentError: c.msg,
		}
		rep := diagnose.Analyze(in)
		var found *diagnose.Finding
		for i := range rep.Findings {
			if rep.Findings[i].Code == "agent.error" {
				found = &rep.Findings[i]
			}
		}
		if found == nil {
			t.Errorf("%q: 应报告 agent.error: %v", c.msg, codes(rep))
			continue
		}
		if !strings.Contains(found.Detail, c.wantKind) {
			t.Errorf("%q 应归类为含 %q，实际 %q", c.msg, c.wantKind, found.Detail)
		}
	}
}

// TestAgentErrorBlocks 验证 agent 出错时阶段判为阻塞且建议可执行。
func TestAgentErrorBlocks(t *testing.T) {
	in := diagnose.Input{
		Stage:          stage(6, workflow.StatusReviewing),
		GateOverall:    "pass",
		AgentAvailable: true, ToolsBinOK: true,
		LastAgentError: "rate_limit_error: 已达到 Token Plan 用量上限 (2056)",
	}
	rep := diagnose.Analyze(in)
	if !rep.Blocked {
		t.Fatal("agent 出错应判为阻塞")
	}
	var action string
	for _, f := range rep.Findings {
		if f.Code == "agent.error" {
			action = f.NextAction
		}
	}
	if !strings.Contains(action, "充值") && !strings.Contains(action, "升级") {
		t.Errorf("额度类错误的建议应指向充值/升级: %q", action)
	}
}
