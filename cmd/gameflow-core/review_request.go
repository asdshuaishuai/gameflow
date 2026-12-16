package main

import (
	"context"
	"fmt"
	"strings"

	"gameflow/internal/acpclient"
	"gameflow/internal/ipc"
	"gameflow/internal/projectstore"
	"gameflow/internal/review"
	"gameflow/internal/workflow"
)

// review/request：为阶段开一个**独立审查会话**并注入审查契约。
//
// 这是 docs/03 §4 的"审查者不是产出者"落到产品上的关键一步：
//   - 审查者是独立 ACP session（不同 role，可与产出者不同 agent）
//   - 它的 prompt 里写明要用 MCP 工具提交结构化报告，而不是自由文本
//   - 它通过 gameflow_review_submit 提交后，由已有路径驱动 T9/T10/T11
//
// 空闲时（还没有 reviewing）返回明确错误，而不是静默什么都不做。
func (c *core) reviewRequest(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}

	unlock := c.stageLocks.Lock(p.StageID)
	st, err := workflow.Load(c.store, p.StageID)
	unlock()
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}
	if st.Status != workflow.StatusReviewing {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "当前状态是 " + string(st.Status) + "，只有 reviewing 才能发起审查"}
	}

	agentID := p.AgentID
	if agentID == "" {
		agentID = c.agentForRole(RoleReviewer)
	}
	if agentID == "" {
		agentID = "mock"
	}
	role := RoleReviewer

	// 复用或新建审查会话
	c.mu.Lock()
	sess := c.sessions[sessionKey(p.StageID, role)]
	agent, ok := c.agents[agentID]
	c.mu.Unlock()
	if !ok {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "未知 agent: " + agentID}
	}

	round := st.Rounds.Review + 1
	if sess == nil {
		in := acpclient.OpenSessionInput{Cwd: c.root}
		if c.toolsBin != "" {
			in.MCPServers = []acpclient.MCPServerConfig{{
				Name:    "gameflow",
				Command: c.toolsBin,
				Args:    []string{"--project", c.root},
			}}
		}
		handle, oerr := agent.OpenSession(ctx, in)
		if oerr != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "创建审查会话失败: " + oerr.Error()}
		}
		sess = &agentSession{stageID: p.StageID, role: role, agentID: agentID, handle: handle}
		c.mu.Lock()
		c.sessions[sessionKey(p.StageID, role)] = sess
		c.mu.Unlock()

		c.startSessionBridge(sess)

		rev := c.bump()
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type": "session.opened", "revision": rev, "stageId": p.StageID,
			"role": role, "agentId": agentID, "sessionId": handle.SessionID(),
		})
	}

	// 注入审查契约：明确要求结构化提交，并给出报告 schema 要点。
	prompt := reviewPrompt(p.StageID, round, st)

	// **必须异步**：IPC 命令是 FIFO 串行处理的，若在处理器里同步等待整轮，
	// 审查者回合中需要回调 Core 的 MCP/权限通道的命令会全部排不进来，
	// 表现为"发了审查但完全没有输出、也没有工具调用"，取消也永远排不到
	// （实测：reviewer 回合 delay 4s，期间任何命令都被阻塞 4.007s）。
	// vision/request 已按此修复，这里对齐。
	go func(s *agentSession, text string) {
		res, perr := s.handle.Prompt(context.Background(), acpclient.PromptInput{
			Blocks: []acpclient.PromptBlock{{Kind: "text", Text: text}},
		})
		c.recordUsage(context.Background(), s.stageID, s.role, res)
		if perr != nil {
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "review.failed", "stageId": s.stageID, "round": round,
				"message": perr.Error(),
			})
			return
		}
		// 回合结束后补编排副作用（running→返工 / halted→升级 / signable→等人签）。
		// 它需要读阶段状态，放在这里而不是命令处理器里，避免阻塞命令队列。
		_, _, _ = c.consumeReviewOutcome(context.Background(), s.stageID, s)
	}(sess, prompt)

	return map[string]any{
		"reviewing": true,
		"round":     round,
		"started":   true,
		"agentId":   agentID,
		// 真实结论在审查者通过 MCP 提交后由 review.completed 事件给出，
		// 这里不假装已有 transition。
		"message": "审查回合已发起（异步）；审查者提交报告后事件 review.completed 会到达",
	}, nil
}

// consumeReviewOutcome 处理审查回合结束后的状态推进。
//
// 审查 agent 应该通过 MCP 的 gameflow_review_submit 提交报告；提交动作本身
// 已经驱动了 T9/T10/T11，所以这里只需要读一次阶段状态，并把结果回给调用方。
// 如果 agent 没有提交报告，阶段仍停在 reviewing——此时我们把这件事显式报出来，
// 而不是假装通过（docs/03 G7：agent 不能自证）。
func (c *core) consumeReviewOutcome(ctx context.Context, stageID int, sess *agentSession) (map[string]any, bool, error) {
	unlock := c.stageLocks.Lock(stageID)
	defer unlock()

	st, err := workflow.Load(c.store, stageID)
	if err != nil {
		return nil, false, err
	}

	// 审查者通过 **MCP 工具**（独立进程）提交报告时，T9/T10/T11 是在那个进程里
	// 推进的，Core 的 review/submit 命令并不会执行。所以这里必须补上编排副作用：
	//   - running  → 说明走了 T10（审查 FAIL 且还有轮次）→ 自动带意见返工
	//   - halted   → 说明走了 T11（轮次耗尽）→ 升级人工，不自动返工
	//   - signable → 走了 T9，等人签署
	round := st.Rounds.Review
	autoRevised := false
	switch {
	case st.Status == workflow.StatusRunning:
		if ferr := c.feedBackToProducer(ctx, stageID, round, sess.agentID); ferr != nil {
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "revise.failed", "stageId": stageID, "round": round, "message": ferr.Error(),
			})
		} else {
			autoRevised = true
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "revise.sent", "stageId": stageID, "round": round, "auto": true,
			})
		}
	case st.Status == workflow.StatusHalted && st.Flags.NeedsHuman:
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type": "review.escalated", "stageId": stageID, "round": round,
			"reason": "审查轮次耗尽，需要人工裁决",
		})
	}

	out := map[string]any{
		"stage":        st,
		"transition":   "",
		"status":       string(st.Status),
		"stillWaiting": st.Status == workflow.StatusReviewing,
		"autoRevise":   autoRevised,
	}
	return out, st.Status == workflow.StatusReviewing, nil
}

// startSessionBridge 启动事件桥（产出者与审查者共用）。
func (c *core) startSessionBridge(sess *agentSession) {
	go func(s *agentSession) {
		for ev := range s.handle.Events() {
			if ev.Type == acpclient.EventPermissionRequest {
				continue
			}
			if ev.Type == acpclient.EventTurnEnd {
				if ev.StopReason == "error" && ev.ErrorMessage != "" {
					c.mu.Lock()
					c.lastAgentError = ev.ErrorMessage
					c.mu.Unlock()
				} else if ev.StopReason != "error" {
					c.mu.Lock()
					c.lastAgentError = ""
					c.mu.Unlock()
				}
				_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
					"type": "agent.turn", "stageId": s.stageID, "role": s.role,
					"agentId": s.agentID, "stopReason": ev.StopReason,
					"error": ev.ErrorMessage,
				})
				if s.role == RoleProducer {
					go c.advanceAfterTurn(context.Background(), s.stageID, ev.StopReason)
				}
				continue
			}
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "agent.event", "stageId": s.stageID, "role": s.role,
				"agentId": s.agentID, "event": ev,
			})
		}
	}(sess)
}

// reviewPrompt 生成审查契约提示词。
func reviewPrompt(stageID, round int, st *workflow.Stage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "你是这条游戏生产线的**独立审查者**，正在审查阶段 %d「%s」（第 %d 轮）。\n\n", stageID, st.Name, round)
	b.WriteString("你的职责：核对产出是否满足该阶段的门禁要求与质量标准。你不是产出者，不要修改产出。\n\n")
	b.WriteString("请按以下步骤工作：\n")
	fmt.Fprintf(&b, "1. 调用 MCP 工具 `gameflow_stage_get`（stage=%d）读取该阶段的检查要求与上游状态。\n", stageID)
	fmt.Fprintf(&b, "2. 调用 `gameflow_artifact_read`（stage=%d）读取产出摘要；需要细节时带 path 读具体文件。\n", stageID)
	fmt.Fprintf(&b, "3. 如有需要，调用 `gameflow_gate_run`（stage=%d）复跑门禁，核对机器证据。\n", stageID)
	b.WriteString("4. 最后**必须**调用 `gameflow_review_submit` 提交结构化报告：\n")
	b.WriteString("   - dimensions：至少 3 个维度，每个 0–3 分（如 完整性/一致性/可执行性）\n")
	b.WriteString("   - issues：每条含 id、severity（P0/P1/P2）、title；P0 表示必须修，P1/P2 作为警告\n")
	b.WriteString("   - summary：一句话结论\n\n")
	b.WriteString("判定规则（由引擎计算，你只需如实给分与列问题）：存在 P0 或任一维度 ≤1 分即 FAIL。\n")
	b.WriteString("不要用自由文本写“结论：PASS”——那种结论不会被识别，视为未提交。\n")
	return b.String()
}

// revise/request：把审查意见回灌给产出者，让 agent 带意见修改。
//
// 对应 docs/05 §5.5 的"带意见让 agent 修改"：
//   - 阶段在 signable（人看了证据不满意）→ T13 REDO → running
//   - 阶段在 halted 且 needsHuman（审查轮次耗尽）→ T2 START → running
//
// 然后把「审查意见摘要 + 人的补充」作为 prompt 发给 producer 会话。
//
// 关键点：意见来自**结构化审查报告**（issues + 警告），不是自由文本拼接，
// 这样 agent 拿到的是可执行的问题清单。
func (c *core) reviseRequest(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}

	unlock := c.stageLocks.Lock(p.StageID)
	st, err := workflow.Load(c.store, p.StageID)
	unlock()
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}

	// 允许回灌的状态：signable（人否决）、halted+needsHuman（轮次耗尽）
	var ev workflow.Event
	switch {
	case st.Status == workflow.StatusSignable:
		ev = workflow.EvRedo // T13
	case st.Status == workflow.StatusHalted && st.Flags.NeedsHuman:
		ev = workflow.EvStart // T2
	default:
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "当前状态是 " + string(st.Status) + "，只有 signable 或 halted(needsHuman) 才能带意见修改"}
	}

	in := workflow.Input{Cause: "revise: " + p.Text}
	res, saved, err := workflow.ApplyAndSave(ctx, c.store, p.StageID, ev, in, requestIDOr(""))
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "推进到修改轮失败: " + err.Error()}
	}
	if !res.Applied {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "无法进入修改轮: " + res.Reason}
	}
	c.emitStageChanged(saved, res.Transition)

	// 取最近一次审查报告，拼出结构化意见
	feedback := c.buildReviewFeedback(p.StageID, st.Rounds.Review)
	if p.Text != "" {
		feedback += "\n\n## 人的补充意见\n" + p.Text
	}

	// 找 producer 会话；没有就建一个
	c.mu.Lock()
	sess := c.sessions[sessionKey(p.StageID, RoleProducer)]
	c.mu.Unlock()
	if sess == nil {
		agentID := p.AgentID
		if agentID == "" {
			agentID = "mock"
		}
		c.mu.Lock()
		agent, ok := c.agents[agentID]
		c.mu.Unlock()
		if !ok {
			return map[string]any{
				"transition": res.Transition, "stage": saved,
				"feedback": feedback, "sent": false,
				"hint": "已进入修改轮，但没有可用的产出者会话（先 agent/connect + session/open）",
			}, nil
		}
		openIn := acpclient.OpenSessionInput{Cwd: c.root}
		if c.toolsBin != "" {
			openIn.MCPServers = []acpclient.MCPServerConfig{{
				Name: "gameflow", Command: c.toolsBin, Args: []string{"--project", c.root},
			}}
		}
		handle, oerr := agent.OpenSession(ctx, openIn)
		if oerr != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "创建产出者会话失败: " + oerr.Error()}
		}
		sess = &agentSession{stageID: p.StageID, role: RoleProducer, agentID: agentID, handle: handle}
		c.mu.Lock()
		c.sessions[sessionKey(p.StageID, RoleProducer)] = sess
		c.mu.Unlock()
		c.startSessionBridge(sess)
	}

	// 异步发 prompt（与 session/prompt 一致：不阻塞命令队列）
	go func(s *agentSession, text string) {
		_, _ = s.handle.Prompt(context.Background(), acpclient.PromptInput{
			Blocks: []acpclient.PromptBlock{{Kind: "text", Text: text}},
		})
	}(sess, feedback)

	return map[string]any{
		"transition": res.Transition,
		"stage":      saved,
		"feedback":   feedback,
		"sent":       true,
	}, nil
}

// buildReviewFeedback 把最近一次结构化审查报告转成给产出者的修改指令。
func (c *core) buildReviewFeedback(stageID, round int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## 审查意见（阶段 %d 第 %d 轮未通过）\n\n", stageID, round)
	fmt.Fprintf(&b, "请针对以下问题修改产出，然后调用 `gameflow_gate_run`（stage=%d）自检。\n\n", stageID)

	rep, err := projectstore.ReadDoc[*review.Report](c.store, review.DocID(stageID, round))
	if err != nil {
		// 报告缺失时的措辞要说清**真实原因**，而不是给一个误导的建议。
		// 实测踩到：从 signable 发起 revise 时如果报告文件缺失，
		// 原来写"请重新跑一次门禁并等待审查"——但门禁已经过了，
		// 重跑门禁不会产生审查报告，照着做只会白等一轮。
		fmt.Fprintf(&b, "（阶段 %d 第 %d 轮的审查报告文件缺失：%s）\n\n",
			stageID, round, err.Error())
		b.WriteString("可能原因：本轮审查是通过 `stage/apply REVIEW_END` 直接推进的，未经真实审查会话。\n\n")
		fmt.Fprintf(&b, "**解决办法**：用 `review/request`（stage=%d）重新发起一次真实审查，\n", stageID)
		b.WriteString("审查者提交报告后再用 `revise/request` 返工；或直接把人的意见转述给 agent。\n")
		return b.String()
	}

	if len(rep.Issues) > 0 {
		b.WriteString("### 必须处理的问题\n")
		for _, is := range rep.Issues {
			fmt.Fprintf(&b, "- **[%s] %s**：%s\n", is.Severity, is.ID, is.Title)
			if is.Evidence != "" {
				fmt.Fprintf(&b, "  - 证据：%s\n", is.Evidence)
			}
			if is.Suggestion != "" {
				fmt.Fprintf(&b, "  - 建议：%s\n", is.Suggestion)
			}
		}
		b.WriteString("\n")
	}
	if len(rep.Warnings) > 0 {
		b.WriteString("### 需要确认的警告\n")
		for _, w := range rep.Warnings {
			fmt.Fprintf(&b, "- %s\n", w)
		}
		b.WriteString("\n")
	}
	if rep.Summary != "" {
		fmt.Fprintf(&b, "### 审查者总结\n%s\n", rep.Summary)
	}
	return b.String()
}
