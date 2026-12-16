package main

import (
	"context"
	"fmt"
	"time"

	"gameflow/internal/acpclient"

	"gameflow/internal/gate"
	"gameflow/internal/ipc"
	"gameflow/internal/milestone"
	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

// runMilestone 实现"运行到里程碑"（docs/07 M2）：连续推进到目标阶段。
//
// 每一步只做**决策**里指定的一个动作，然后重新决策；这样任何时刻停下
// 都不会留下半完成状态，也让"停在哪、为什么停"始终可解释。
//
// 停下条件（全部来自 milestone.Decide）：目标达成 / 需人签署 / 需人裁决 /
// 门禁失败或无法判定 / 预算耗尽 / agent 不可用。
func (c *core) runMilestone(ctx context.Context, p commandParams) (any, error) {
	if p.TargetStage < 1 || p.TargetStage > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "targetStage 必须在 1..10 之间"}
	}
	mode := milestone.Mode(p.Mode)
	if mode == "" {
		mode = milestone.ModeToMilestone
	}

	budget := milestone.Budget{
		MaxStages:       p.MaxStages,
		MaxDurationSec:  p.MaxDurationSec,
		MaxCostUSD:      p.MaxCostUSD,
		MaxReviewRounds: c.projectConfig().Limits.MaxReviewRounds,
	}
	started := time.Now()
	advanced := 0
	var trace []map[string]any

	// 循环上限：防止策略有 bug 时无限循环
	const maxSteps = 40

	for step := 0; step < maxSteps; step++ {
		state, err := c.milestoneState(p.TargetStage, mode, budget, advanced, started)
		if err != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: err.Error()}
		}
		d := milestone.Decide(state)

		if d.Stop {
			trace = append(trace, map[string]any{
				"step": step, "stop": true, "reason": d.Reason, "message": d.Message,
			})
			rev := c.bump()
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "milestone.stopped", "revision": rev,
				"target": p.TargetStage, "reason": d.Reason, "message": d.Message,
				"advanced": advanced,
			})
			return map[string]any{
				"target": p.TargetStage, "mode": mode,
				"stopped": true, "reason": d.Reason, "message": d.Message,
				"nextAction": d.NextAction, "advanced": advanced,
				"elapsedSec": int(time.Since(started).Seconds()),
				"trace":      trace,
			}, nil
		}

		// 执行一步动作
		acted, aerr := c.applyMilestoneAction(ctx, d, p)
		trace = append(trace, map[string]any{
			"step": step, "stage": d.NextStage, "action": d.Action,
			"message": d.Message, "ok": aerr == nil,
		})
		if aerr != nil {
			// 不把错误吞掉：作为停下原因返回（下一轮 Decide 也会看到 LastError）
			rev := c.bump()
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "milestone.stopped", "revision": rev, "target": p.TargetStage,
				"reason": milestone.StopAgentUnavailable, "message": aerr.Error(),
				"advanced": advanced,
			})
			return map[string]any{
				"target": p.TargetStage, "mode": mode, "stopped": true,
				"reason": milestone.StopAgentUnavailable, "message": aerr.Error(),
				"advanced": advanced, "trace": trace,
			}, nil
		}
		if acted {
			advanced++
		}

		// 等待类动作（agent 回合进行中）：**阻塞等回合结束**，而不是空转。
		//
		// 早期这里是固定 sleep 20ms 后重试，结果 maxSteps 很快被空转耗尽
		// （实测：40 步全是 wait_turn，一个阶段都没推进，最后报"步数上限"）。
		// 正确做法是等状态真的变化——这里用轮询 + 退避，并给出明确上限。
		if d.Action == milestone.ActionWaitTurn {
			// 超时取 maxDurationSec（用户设的总预算），未设则默认 10 分钟。
			// 真实 agent 一个回合常需 3–6 分钟（产出多个文档），
			// 早期写死 180s 会误判"超时"（实测踩到）。
			waitTimeout := 10 * time.Minute
			if p.MaxDurationSec > 0 {
				waitTimeout = time.Duration(p.MaxDurationSec) * time.Second
			}
			if waited := c.waitForStageChange(ctx, d.NextStage, waitTimeout); !waited {
				rev := c.bump()
				_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
					"type": "milestone.stopped", "revision": rev, "target": p.TargetStage,
					"reason": "needs_human", "message": "等待 agent 回合结束超时",
					"advanced": advanced,
				})
				return map[string]any{
					"target": p.TargetStage, "mode": mode, "stopped": true,
					"reason": "needs_human", "message": "等待 agent 回合结束超时（3 分钟）",
					"advanced": advanced, "trace": trace,
				}, nil
			}
			// 状态已变（回合结束），步数不增加——等待不是推进
			continue
		}

		// 非等待动作之间让出 CPU，避免紧循环
		time.Sleep(10 * time.Millisecond)
	}

	return map[string]any{
		"target": p.TargetStage, "mode": mode, "stopped": true,
		"reason":   milestone.StopBudgetExhausted,
		"message":  fmt.Sprintf("达到单次运行步数上限，已推进 %d 步", maxSteps),
		"advanced": advanced, "trace": trace,
	}, nil
}

// milestoneState 收集当前各阶段状态，构造决策输入。
func (c *core) milestoneState(target int, mode milestone.Mode,
	budget milestone.Budget, advanced int, started time.Time) (milestone.State, error) {

	stages := map[int]*workflow.Stage{}
	for i := 1; i <= 10; i++ {
		if st, err := workflow.Load(c.store, i); err == nil {
			stages[i] = st
		}
	}

	// 花费（来自阶段用量汇总）
	var cost float64
	for _, st := range stages {
		if st.Usage.CostUSD != nil {
			cost += *st.Usage.CostUSD
		}
	}

	c.mu.Lock()
	agentAvail := len(c.agents) > 0
	c.mu.Unlock()

	// 当前关注阶段：取目标之前第一个未签署的
	current := target
	for i := 1; i <= target; i++ {
		if st, ok := stages[i]; ok && st.Status != workflow.StatusSigned {
			current = i
			break
		}
	}

	return milestone.State{
		Stages: stages, Target: target, Mode: mode, Current: current,
		Deps: stageDeps, Budget: budget,
		StagesAdvanced: advanced,
		ElapsedSec:     int(time.Since(started).Seconds()),
		CostUSD:        cost,
		AgentAvailable: agentAvail,
	}, nil
}

// applyMilestoneAction 执行一步编排动作。返回是否算"推进了一步"。
func (c *core) applyMilestoneAction(ctx context.Context, d milestone.Decision,
	p commandParams) (bool, error) {

	switch d.Action {
	case milestone.ActionStartStage:
		// 开始阶段 = 给 agent 发 prompt（需要会话）。
		// 若阶段是 idle，先 T1；若是 halted，走 T2。
		st, err := workflow.Load(c.store, d.NextStage)
		if err != nil {
			return false, err
		}
		if st.Status == workflow.StatusIdle || st.Status == workflow.StatusHalted {
			if _, _, aerr := c.ensureRunning(ctx, d.NextStage); aerr != nil {
				return false, aerr
			}
		}
		// 没有会话时自动创建（"运行到里程碑"应该能从零开始一条命令推到签署点）。
		// 只有真的连不上 agent 才报错。
		c.mu.Lock()
		sess := c.sessions[sessionKey(d.NextStage, RoleProducer)]
		c.mu.Unlock()
		if sess == nil {
			if _, oerr := c.sessionOpen(ctx, commandParams{
				StageID: d.NextStage, AgentID: c.agentForRole(RoleProducer), Role: RoleProducer,
			}); oerr != nil {
				return false, fmt.Errorf("阶段 %d 无法创建产出者会话: %w", d.NextStage, oerr)
			}
			c.mu.Lock()
			sess = c.sessions[sessionKey(d.NextStage, RoleProducer)]
			c.mu.Unlock()
			if sess == nil {
				return false, fmt.Errorf("阶段 %d 会话创建后仍不可用", d.NextStage)
			}
		}
		// 真正发起产出：发一条"按阶段要求补齐产出"的 prompt（异步）。
		// 没有这一步，编排器只会把阶段置为 running 然后原地等待，永远推不动。
		go func(s *agentSession, stage int) {
			_, _ = s.handle.Prompt(context.Background(), acpclient.PromptInput{
				Blocks: []acpclient.PromptBlock{{Kind: "text", Text: producerPrompt(stage)}},
			})
		}(sess, d.NextStage)
		return true, nil

	case milestone.ActionRunGate:
		if _, _, _, _, _, gerr := c.evaluateAndSaveGate(ctx, d.NextStage, ""); gerr != nil {
			return false, gerr
		}
		// 门禁后推进状态（T7/T8）
		//
		// 注意 st.CurrentGate 可能为 nil：状态是 gatable 但门禁报告尚未回写到阶段文档
		// （evaluateAndSaveGate 内部才写）。早期这里直接解引用导致 **Core 进程 panic**
		// （实测：全量测试偶发崩溃，栈在 milestone.go:232）。
		if st, serr := workflow.Load(c.store, d.NextStage); serr == nil &&
			st.Status == workflow.StatusGatable && st.CurrentGate != nil {
			if rep, rerr := projectstore.ReadDoc[*gate.Report](c.store,
				gate.DocID(d.NextStage, st.CurrentGate.Revision)); rerr == nil {
				in := workflow.Input{Gate: &workflow.GateFacts{
					Overall: rep.Overall, Revision: st.CurrentGate.Revision,
					Path: gate.RelPath(d.NextStage, st.CurrentGate.Revision),
				}}
				_, _, _ = workflow.ApplyAndSave(ctx, c.store, d.NextStage, workflow.EvEvaluate, in, "")
			}
		}
		return true, nil

	case milestone.ActionRequestReview:
		_, rerr := c.reviewRequest(ctx, commandParams{
			StageID: d.NextStage, AgentID: c.agentForRole(RoleReviewer),
		})
		if rerr != nil {
			return false, rerr
		}
		return true, nil

	case milestone.ActionSkipToNext:
		return false, nil

	case milestone.ActionWaitTurn, milestone.ActionWaitSignoff, milestone.ActionWaitHuman:
		// 等待类动作：不改变任何状态，也不应计入"推进步数"——
		// 否则预算会被"等待同阶段产出"消耗掉。
		return false, nil
	}
	return false, nil
}

// producerPrompt 是编排器自动发起产出时给 agent 的指令。
//
// 它要求 agent **用 MCP 工具自检到 pass** 再结束——这样编排器拿到的
// 是"agent 自己认为够了"的产出，后续门禁才有意义（门禁独立判断，不信任自报）。
func producerPrompt(stage int) string {
	return fmt.Sprintf(
		"你在这条游戏生产线中负责阶段 %d 的产出。\n\n"+
			"1. 调用 `gameflow_stage_get`（stage=%d）读取该阶段的检查要求与产出清单。\n"+
			"2. 按清单在 context/ 下创建必需的产出文件（内容要实质，不要占位）。\n"+
			"3. 调用 `gameflow_gate_run`（stage=%d）自检；若未通过，按 blocking 项补齐后重跑，直到 overall=pass。\n"+
			"4. 简短汇报你产出了什么。\n\n"+
			"注意：门禁是独立判定的，不要试图绕过或伪造产出。",
		stage, stage, stage)
}

// waitForStageChange 阻塞等待阶段状态发生变化（agent 回合结束会触发 T3 并改状态）。
//
// 用轮询 + 退避而不是事件订阅：编排器与事件桥是不同 goroutine，
// 订阅需要额外通道管理；这里 20ms 起、逐步退到 200ms，对本地状态文件足够。
func (c *core) waitForStageChange(ctx context.Context, stageID int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	backoff := 20 * time.Millisecond
	var last string
	if st, err := workflow.Load(c.store, stageID); err == nil {
		last = string(st.Status)
	}
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false
		default:
		}
		time.Sleep(backoff)
		if backoff < 200*time.Millisecond {
			backoff += 20 * time.Millisecond
		}
		st, err := workflow.Load(c.store, stageID)
		if err != nil {
			continue
		}
		if string(st.Status) != last {
			return true
		}
	}
	return false
}
