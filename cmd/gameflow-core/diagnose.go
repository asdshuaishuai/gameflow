package main

import (
	"context"

	"gameflow/internal/diagnose"
	"gameflow/internal/engine"
	"gameflow/internal/gate"
	"gameflow/internal/ipc"
	"gameflow/internal/projectstore"
	"gameflow/internal/review"
	"gameflow/internal/vision"
	"gameflow/internal/workflow"
)

// stageDiagnose 回答"这个阶段为什么动不了"（docs/03 §7 的运维能力）。
//
// 只读：不修改任何状态。一次列出全部阻塞原因，每条带可执行的下一步建议。
func (c *core) stageDiagnose(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	st, err := workflow.Load(c.store, p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}

	in := diagnose.Input{Stage: st, DependsOn: stageDeps[p.StageID], Deps: map[int]*workflow.Stage{}}
	for _, d := range in.DependsOn {
		if ds, derr := workflow.Load(c.store, d); derr == nil {
			in.Deps[d] = ds
		}
	}

	// 门禁
	if st.CurrentGate != nil {
		in.GateOverall = st.CurrentGate.Overall
		if rep, rerr := projectstore.ReadDoc[*gate.Report](c.store,
			gate.DocID(p.StageID, st.CurrentGate.Revision)); rerr == nil {
			in.GateBlocking = rep.Blocking
			in.GateWarnings = rep.Warnings
			if rep.Overall != "" {
				in.GateOverall = rep.Overall
			}
		}
	}

	// 审查
	cfg := c.projectConfig()
	in.MaxReviewRounds = cfg.Limits.MaxReviewRounds
	if st.Rounds.Review > 0 {
		if rep, rerr := projectstore.ReadDoc[*review.Report](c.store,
			review.DocID(p.StageID, st.Rounds.Review)); rerr == nil {
			in.ReviewExists = true
			in.ReviewVerdict = rep.Verdict
			in.ReviewWarnings = rep.Warnings
			in.ReviewRound = st.Rounds.Review
		}
	}
	if st.CurrentReview != nil && in.ReviewVerdict == "" {
		in.ReviewVerdict = st.CurrentReview.Verdict
		in.ReviewRound = st.CurrentReview.Round
	}

	// 视觉：仅当项目启用视觉验收时收集 L2 检查项
	if cfg.Project.Vision.IsEnabled() {
		reg := gate.DefaultRegistry().WithVision()
		for _, sp := range reg.For(p.StageID) {
			if sp.Layer == 2 {
				in.VisionCheckIDs = append(in.VisionCheckIDs, sp.ID)
			}
		}
		if len(in.VisionCheckIDs) > 0 {
			in.VisionCards = vision.LoadCards(c.root, p.StageID, in.VisionCheckIDs)
		}
	}

	// 编排环境
	c.mu.Lock()
	in.AgentAvailable = len(c.agents) > 0
	in.LastAgentError = c.lastAgentError
	c.mu.Unlock()
	in.ToolsBinOK = c.toolsBin != ""
	in.EngineID = cfg.Project.Engine.ID
	if in.EngineID != "" {
		if a, ok := engine.DefaultRegistry().Get(engine.EngineID(in.EngineID)); ok {
			in.EngineAdapterAvailable = true
			in.EngineDeferred = a.Support() == engine.EngineDeferred
		}
	}

	rep := diagnose.Analyze(in)
	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "stage.diagnosed", "revision": rev, "stageId": p.StageID, "blocked": rep.Blocked,
	})
	return rep, nil
}

// stageDiagnoseAll 诊断全部阶段（"整条流水线卡在哪"）。
func (c *core) stageDiagnoseAll(ctx context.Context) (any, error) {
	reports := make([]diagnose.StageReport, 0, 10)
	for i := 1; i <= 10; i++ {
		if _, err := workflow.Load(c.store, i); err != nil {
			continue
		}
		raw, err := c.stageDiagnose(ctx, commandParams{StageID: i})
		if err != nil {
			continue
		}
		reports = append(reports, raw.(diagnose.StageReport))
	}
	return map[string]any{"stages": reports}, nil
}
