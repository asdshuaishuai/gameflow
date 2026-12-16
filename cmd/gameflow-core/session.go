package main

import (
	"context"
	"fmt"
	"gameflow/internal/projectstore"
	"strings"
	"sync"
	"time"

	"gameflow/internal/acpclient"
	"gameflow/internal/gate"
	"gameflow/internal/ipc"
	"gameflow/internal/project"
	"gameflow/internal/workflow"
)

// agentSession 是一个绑定到阶段的 ACP 会话（docs/03 §7.1 的 producer 会话）。
// 会话角色（docs/03 §7.1）：产出者与审查者必须是不同 session。
const (
	RoleProducer = "producer"
	RoleReviewer = "reviewer"
	RoleVision   = "vision"
)

type agentSession struct {
	stageID int
	role    string
	agentID string
	handle  acpclient.SessionHandle
}

// sessionKey 是"阶段 + 角色"的复合键。
func sessionKey(stageID int, role string) string {
	return fmt.Sprintf("%d:%s", stageID, role)
}

// permissionBroker 把 agent 的权限请求转成 UI 事件，并等待人的裁决。
//
// 安全默认（docs/00 P5）：UI 未回应、超时、连接断开都按"拒绝"处理，
// 绝不在无人确认时自动放行。
// 非交互模式下的权限策略（docs/00 P5 在无人值守场景的落地）。
const (
	// PolicyAsk 是默认：事件发给 UI 等待裁决，无人回应则拒绝。
	PolicyAsk = "ask"
	// PolicyAllowReadOnly 只自动允许只读工具，其余仍需人确认（默认拒绝）。
	PolicyAllowReadOnly = "allow_readonly"
	// PolicyAllowContract 在只读之外，还自动允许 gameflow_* 编排工具——
	// 它们的写操作受 Project Store 约束（原子写、幂等、schema 校验），
	// 不会任意改文件。这是无人值守跑通"产出→审查→签署"的推荐档位。
	PolicyAllowContract = "allow_contract"
	// PolicyAllowAll 仅用于受控自动化测试，必须显式开启。
	PolicyAllowAll = "allow_all"
)

type permissionBroker struct {
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan acpclient.PermissionDecision
	timeout time.Duration
	policy  string
}

// autoDecide 在策略允许时直接裁决；ok=false 表示仍需问人。
func (b *permissionBroker) autoDecide(req acpclient.PermissionRequest) (acpclient.PermissionDecision, bool) {
	allow := func() (acpclient.PermissionDecision, bool) {
		for _, o := range req.Options {
			if o.Kind == "allow_once" || o.Kind == "allow_always" {
				return acpclient.PermissionDecision{Allowed: true, OptionID: o.ID}, true
			}
		}
		return acpclient.PermissionDecision{Allowed: false}, true
	}
	switch b.policy {
	case PolicyAllowAll:
		return allow()
	case PolicyAllowReadOnly:
		if isReadOnlyTool(req) {
			return allow()
		}
		return acpclient.PermissionDecision{Allowed: false}, true
	case PolicyAllowContract:
		// 只读工具 + 契约内工具（gameflow_*）放行；其余（任意文件写、shell）仍拒绝。
		if isReadOnlyTool(req) || isContractTool(req) {
			return allow()
		}
		return acpclient.PermissionDecision{Allowed: false}, true
	default:
		return acpclient.PermissionDecision{}, false
	}
}

// isContractTool 判断是否是 gameflow_* 编排工具。
//
// 这些工具的写操作都经 Project Store（原子写/幂等/路径安全），它们是
// "编排契约内的写"，而不是任意文件写，因此可以在无人值守时放行。
func isContractTool(req acpclient.PermissionRequest) bool {
	title := strings.ToLower(req.Title)
	if strings.Contains(title, "gameflow_") || strings.Contains(title, "gameflow:") {
		return true
	}
	// 有些 agent 把 MCP 服务器名放在 toolCall.ID / kind 里。
	id := strings.ToLower(req.ToolCall.ID)
	return strings.Contains(id, "gameflow")
}

// isReadOnlyTool 判断工具是否只读（ACP ToolKind + 标题兜底）。
func isReadOnlyTool(req acpclient.PermissionRequest) bool {
	switch req.ToolCall.Kind {
	case "read", "search", "fetch", "think":
		return true
	}
	title := strings.ToLower(req.Title)
	for _, k := range []string{"read", "search", "list", "get", "query", "fetch"} {
		if strings.Contains(title, k) {
			return true
		}
	}
	return false
}

func newPermissionBroker(policy string) *permissionBroker {
	if policy == "" {
		policy = PolicyAsk
	}
	return &permissionBroker{
		pending: make(map[int64]chan acpclient.PermissionDecision),
		timeout: 10 * time.Minute, // docs/06 的 permissionTimeoutMs 默认值
		policy:  policy,
	}
}

func (b *permissionBroker) register() (int64, chan acpclient.PermissionDecision) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	id := b.nextID
	ch := make(chan acpclient.PermissionDecision, 1)
	b.pending[id] = ch
	return id, ch
}

func (b *permissionBroker) resolve(id int64, d acpclient.PermissionDecision) bool {
	b.mu.Lock()
	ch, ok := b.pending[id]
	if ok {
		delete(b.pending, id)
	}
	b.mu.Unlock()
	if ok {
		ch <- d
	}
	return ok
}

func (b *permissionBroker) forget(id int64) {
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}

// —— 会话命令 ——

// sessionOpen 在已连接的 agent 上开一个阶段会话，并把事件流接到 IPC。
func (c *core) sessionOpen(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	role := p.Role
	if role == "" {
		role = RoleProducer
	}
	if role != RoleProducer && role != RoleReviewer && role != RoleVision {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "role 只能是 producer / reviewer / vision"}
	}
	// 未显式指定 agent 时按**角色绑定**选择（docs/03 §4.2）。
	//
	// 早期这里硬编码回退到 "mock"，使配置里的 roles 绑定完全失效——
	// reviewer 永远和 producer 同一个 agent，等于自己给自己判分。
	agentID := p.AgentID
	if agentID == "" {
		agentID = c.agentForRole(role)
	}

	c.mu.Lock()
	sess := c.sessions[sessionKey(p.StageID, role)]
	agent, ok := c.agents[agentID]
	c.mu.Unlock()
	if !ok {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "未知 agent: " + agentID}
	}
	if sess != nil {
		// 已有会话：直接复用（阶段内连续对话不重开）。
		return map[string]any{"sessionId": sess.handle.SessionID(), "reused": true, "role": role}, nil
	}

	in := acpclient.OpenSessionInput{Cwd: c.root}
	if c.toolsBin != "" {
		// 把编排工具交给 agent：它通过 MCP 读状态、自检门禁、提交审查，
		// 而不是直接改阶段状态文件（docs/02 §3.5）。
		in.MCPServers = []acpclient.MCPServerConfig{{
			Name:    "gameflow",
			Command: c.toolsBin,
			Args:    []string{"--project", c.root},
		}}
	}
	handle, err := agent.OpenSession(ctx, in)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "创建会话失败: " + err.Error()}
	}
	s := &agentSession{stageID: p.StageID, role: role, agentID: agentID, handle: handle}

	c.mu.Lock()
	c.sessions[sessionKey(p.StageID, role)] = s
	c.mu.Unlock()

	// 记录会话到阶段文档（docs/06 §3.2 的 sessions 字段）。
	// 这是"agent 断线后可恢复"的依据：重连时能知道原来用的是哪个 agent、
	// 哪个 native session id，而不是重新开一个空会话。
	c.recordSessionRef(p.StageID, role, agentID, handle.SessionID())

	// 事件桥：把领域事件原样转成 core/event，带上阶段、角色与 agent 标识。
	c.startSessionBridge(s)

	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "session.opened", "revision": rev, "stageId": p.StageID,
		"role": role, "agentId": agentID, "sessionId": handle.SessionID(),
	})
	return map[string]any{"sessionId": handle.SessionID(), "reused": false, "role": role}, nil
}

// sessionPrompt 异步发起一轮 prompt：命令立刻返回，流式事件与结束时的事件
// 走 core/event。
//
// 必须异步：IPC 的命令是 FIFO 串行处理的，若在这里阻塞等待整轮，取消与
// 权限裁决命令就永远排不到，会直接死锁。
func (c *core) sessionPrompt(ctx context.Context, p commandParams) (any, error) {
	role := p.Role
	if role == "" {
		role = RoleProducer
	}
	c.mu.Lock()
	sess := c.sessions[sessionKey(p.StageID, role)]
	c.mu.Unlock()
	if sess == nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "该阶段还没有 " + role + " 会话，请先 session/open"}
	}

	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "agent.turn.started", "revision": rev, "stageId": p.StageID,
	})

	// 发 prompt 前确保阶段处于 running（T1/T2）。这样 UI 只需要"发消息"，
	// 不需要先手动调 stage/apply START——状态机由编排器驱动。
	// 审查者的回合不推进阶段状态（它发生在 reviewing）。
	if role == RoleProducer {
		if _, _, err := c.ensureRunning(ctx, p.StageID); err != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "启动阶段失败: " + err.Error()}
		}
	}

	go func(s *agentSession, text string) {
		// 终止事件由 acpclient 通过事件流投递（保证在流式事件之后），
		// 这里只负责发起这一轮，不再自己发 agent.turn，避免乱序。
		res, _ := s.handle.Prompt(context.Background(), acpclient.PromptInput{
			Blocks: []acpclient.PromptBlock{{Kind: "text", Text: text}},
		})
		// 回合级用量/费用：累加进阶段文档（N6 成本面板的数据源）。
		c.recordUsage(context.Background(), s.stageID, s.role, res)
	}(sess, p.Text)

	return map[string]any{"started": true, "stageId": p.StageID}, nil
}

// sessionCancel 取消当前 turn（docs/03 §2.4：取消不是暂停，会终止执行）。
func (c *core) sessionCancel(ctx context.Context, p commandParams) (any, error) {
	role := p.Role
	if role == "" {
		role = RoleProducer
	}
	c.mu.Lock()
	sess := c.sessions[sessionKey(p.StageID, role)]
	c.mu.Unlock()
	if sess == nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "该阶段还没有 " + role + " 会话"}
	}
	sess.handle.Cancel()
	return map[string]any{"cancelled": true, "stageId": p.StageID}, nil
}

// permissionRespond 回应一个挂起的权限请求。
//
// optionId 为空表示拒绝（按 cancelled 回给 agent）。未知 id 返回错误，
// 让 UI 知道它回应的是一个已经超时/失效的请求。
func (c *core) permissionRespond(ctx context.Context, p commandParams) (any, error) {
	d := acpclient.PermissionDecision{Allowed: false}
	if p.OptionID != "" {
		d = acpclient.PermissionDecision{Allowed: true, OptionID: p.OptionID}
	}
	if !c.perms.resolve(p.PermissionID, d) {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: fmt.Sprintf("权限请求 %d 不存在（可能已超时或已被回应）", p.PermissionID)}
	}
	return map[string]any{"ok": true}, nil
}

// handlePermission 是注入给 acpclient 的权限处理器：发事件给 UI 并阻塞等待裁决。
func (c *core) handlePermission(ctx context.Context, agentID string, req acpclient.PermissionRequest) (acpclient.PermissionDecision, error) {
	// 策略先判：allow_readonly / allow_all 时不打扰人。
	if d, ok := c.perms.autoDecide(req); ok {
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type":     "agent.permission.auto",
			"agentId":  agentID,
			"title":    req.Title,
			"toolCall": req.ToolCall,
			"allowed":  d.Allowed,
			"policy":   c.perms.policy,
		})
		return d, nil
	}

	id, ch := c.perms.register()
	defer c.perms.forget(id)

	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type":      "agent.permission",
		"requestId": id,
		"agentId":   agentID,
		"title":     req.Title,
		"toolCall":  req.ToolCall,
		"options":   req.Options,
	})

	select {
	case d := <-ch:
		return d, nil
	case <-time.After(c.perms.timeout):
		return acpclient.PermissionDecision{Allowed: false}, nil
	case <-ctx.Done():
		return acpclient.PermissionDecision{Allowed: false}, nil
	}
}

// closeSessions 关闭全部会话（shutdown 时调用）。
func (c *core) closeSessions(ctx context.Context) {
	c.mu.Lock()
	sessions := make([]*agentSession, 0, len(c.sessions))
	for key, s := range c.sessions {
		sessions = append(sessions, s)
		delete(c.sessions, key)
	}
	c.mu.Unlock()
	for _, s := range sessions {
		_ = s.handle.Close(ctx)
	}
}

// ensureRunning 把阶段推进到 running：idle → T1，halted → T2，已在 running 则不动。
// 调用方须先取该阶段的分锁（stageLocks），或由命令层的 FIFO 处理保证串行。
func (c *core) ensureRunning(ctx context.Context, stageID int) (workflow.Result, *workflow.Stage, error) {
	unlock := c.stageLocks.Lock(stageID)
	defer unlock()

	st, err := workflow.Load(c.store, stageID)
	if err != nil {
		// 阶段文档还不存在：按默认模板补建（用户可能跳过 project/init 直接用）。
		name := project.StageNames[stageID]
		if name == "" {
			name = fmt.Sprintf("阶段 %d", stageID)
		}
		created := workflow.NewStage(stageID, name)
		out, serr := workflow.Save(ctx, c.store, created, requestIDOr(""), nil)
		if serr != nil || out.Doc == nil {
			return workflow.Result{}, nil, fmt.Errorf("自动创建阶段失败: %v", serr)
		}
		st = out.Doc
	}
	if st.Status == workflow.StatusRunning {
		return workflow.Result{}, st, nil
	}
	if st.Status != workflow.StatusIdle && st.Status != workflow.StatusHalted {
		return workflow.Result{}, nil, fmt.Errorf("阶段当前状态是 %s，不能开始新的回合", st.Status)
	}
	// 依赖门岗：编排器强制，不依赖 UI 的锁提示。
	if ok, missing, _ := c.checkDeps(stageID); !ok {
		return workflow.Result{}, nil, fmt.Errorf("上游阶段未签署: %v", missing)
	}
	res, saved, err := workflow.ApplyAndSave(ctx, c.store, stageID, workflow.EvStart, workflow.Input{}, requestIDOr(""))
	if err != nil {
		return res, nil, err
	}
	if !res.Applied {
		return res, nil, fmt.Errorf("启动阶段被拒绝: %s", res.Reason)
	}
	c.emitStageChanged(saved, res.Transition)
	return res, saved, nil
}

// advanceAfterTurn 是自动编排：AGENT_END → gatable → 自动门禁 → EVALUATE。
//
// docs/03 T3 的副作用就是"自动触发 T7（门禁有失败则 T8）"；docs/06 的
// autoRunGateAfterAgent 控制这一行为。它跑在独立 goroutine 里，避免阻塞
// 事件桥；状态机写操作按阶段串行化（stageLocks）。
func (c *core) advanceAfterTurn(ctx context.Context, stageID int, stopReason string) {
	unlock := c.stageLocks.Lock(stageID)
	needAutoReview := false
	defer func() {
		unlock()
		// 解锁之后才能安全地发起下一轮审查（reviewRequest 会取同一把分锁）。
		if needAutoReview {
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "review.auto", "stageId": stageID, "reason": "返工后自动复审",
			})
			go func() {
				_, _ = c.reviewRequest(context.Background(), commandParams{
					StageID: stageID, AgentID: c.agentForRole(RoleProducer),
				})
			}()
		}
	}()

	st, err := workflow.Load(c.store, stageID)
	if err != nil || st.Status != workflow.StatusRunning {
		return // 阶段已被别的路径推进，放弃
	}

	// T3 / T4
	res, saved, err := workflow.ApplyAndSave(ctx, c.store, stageID, workflow.EvAgentEnd,
		workflow.Input{StopReason: stopReason, Cause: "agent turn ended"}, requestIDOr(""))
	if err != nil || !res.Applied || saved == nil {
		return
	}
	c.emitStageChanged(saved, res.Transition)

	if stopReason != "end_turn" || saved.Status != workflow.StatusGatable {
		return // 异常结束：停在 halted，等人处理
	}

	// 自动跑门禁
	rep, gateRev, cleared, rechecked, recheckStage, err := c.evaluateAndSaveGate(ctx, stageID, "")
	if err != nil {
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type": "gate.error", "stageId": stageID, "message": err.Error(),
		})
		return
	}
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "gate.reported", "stageId": stageID, "gateRevision": gateRev,
		"overall": rep.Overall, "blocking": rep.Blocking, "warnings": rep.Warnings,
		"auto": true, "staleCleared": cleared,
	})
	if cleared {
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type": "stale.cleared", "stageId": stageID,
		})
	}
	if rechecked {
		c.emitStageChanged(recheckStage, "")
	}

	// EVALUATE：全过 → T7（reviewing）；有失败 → T8（halted）
	in := workflow.Input{Gate: &workflow.GateFacts{
		Overall:  rep.Overall,
		Revision: gateRev,
		Path:     gate.RelPath(stageID, gateRev),
	}}
	res2, saved2, err := workflow.ApplyAndSave(ctx, c.store, stageID, workflow.EvEvaluate, in, requestIDOr(""))
	if err != nil {
		return
	}
	if res2.Applied && saved2 != nil {
		c.emitStageChanged(saved2, res2.Transition)
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type": "orchestrator.advanced", "stageId": stageID,
			"transition": res2.Transition, "status": string(saved2.Status), "auto": true,
		})

		// 返工后的自动复审：如果这是"审查判 fail → 返工 → 门禁又过了"的场景，
		// 不能停在 reviewing 等人手动再点一次审查——否则返工闭环断在半路。
		// 判据：进入 reviewing 且此前有 fail 的审查报告（说明刚返工回来）。
		if res2.Transition == "T7" && c.cameFromFailedReview(stageID) {
			// 注意：这里仍持有该阶段的分锁，reviewRequest 也会取同一把锁，
			// 必须等解锁后再触发，否则自死锁（实测踩到：等待事件超时）。
			needAutoReview = true
		}
	}
}

// defaultAgentID 返回首选 agent（优先已连接的、支持图像的，否则第一个）。
// agentForRole 返回某角色应使用的 agent（docs/03 §4.2）。
//
// 顺序：
//  1. 项目配置里显式绑定的 agent（且已连接）
//  2. vision 角色必须有图像能力（G8：否则 L2 会 error，不能拿无视觉 agent 硬上）
//  3. 回退到 defaultAgentID()
//
// 为什么要按角色区分：reviewer 与 producer 是同一个 agent 时，
// 等于自己给自己判分——规范建议交叉审查。
func (c *core) agentForRole(role string) string {
	cfg := c.projectConfig()
	if want := cfg.AgentForRole(role); want != "" {
		c.mu.Lock()
		_, connected := c.agents[want]
		c.mu.Unlock()
		if connected {
			// vision 必须真的能看图，否则 L2 会被记 error（G8），
			// 不如在这里就选一个能看图的。
			if role == RoleVision {
				c.mu.Lock()
				h := c.agents[want]
				c.mu.Unlock()
				if h != nil && !h.Caps().PromptImage {
					// 绑定的 agent 不支持图像 → 继续往下找能看图的
					return c.agentWithImage()
				}
			}
			return want
		}
	}
	if role == RoleVision {
		return c.agentWithImage()
	}
	return c.defaultAgentID()
}

// agentWithImage 找一个支持图像输入的 agent；没有则回退 defaultAgentID。
func (c *core) agentWithImage() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, h := range c.agents {
		if h.Caps().PromptImage {
			return h.ID()
		}
	}
	// 没有能看图的：返回默认（L2 会按 G8 记 error，而不是静默通过）
	for id := range c.agents {
		return id
	}
	return "mock"
}

func (c *core) defaultAgentID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.agents["claude"]; ok {
		return "claude"
	}
	for _, h := range c.agents {
		if h.Caps().PromptImage {
			return h.ID()
		}
	}
	for id := range c.agents {
		return id
	}
	return "mock"
}

// cameFromFailedReview 判断该阶段最近一次审查是否是 fail（即刚返工回来）。
func (c *core) cameFromFailedReview(stageID int) bool {
	st, err := workflow.Load(c.store, stageID)
	if err != nil {
		return false
	}
	if st.Rounds.Review == 0 || st.CurrentReview == nil {
		return false
	}
	return st.CurrentReview.Verdict == "fail"
}

// recordUsage 把一轮的 token 用量与费用累加进阶段文档，并发出用量事件。
//
// 数据来源（docs/03 §6、N6）：
//   - token：ACP 的 PromptResponse.usage（权威值，由 agent 上报）
//   - 费用：usage_update 通知里的 cost（agent 自己的计价）
//
// 不估算、不猜测：agent 没报就用零值，绝不编造数字。
func (c *core) recordUsage(ctx context.Context, stageID int, role string, res acpclient.TurnResult) {
	if res.Usage.InputTokens == 0 && res.Usage.OutputTokens == 0 && res.Cost == nil {
		return // 这个 agent 没上报用量
	}

	unlock := c.stageLocks.Lock(stageID)
	defer unlock()

	st, err := workflow.Load(c.store, stageID)
	if err != nil {
		return
	}
	st.Usage.InputTokens += res.Usage.InputTokens
	st.Usage.OutputTokens += res.Usage.OutputTokens
	if res.Cost != nil {
		prev := 0.0
		if st.Usage.CostUSD != nil {
			prev = *st.Usage.CostUSD
		}
		sum := prev + res.Cost.Amount
		st.Usage.CostUSD = &sum
	}

	expected := st.RevisionValue
	if _, err := workflow.Save(ctx, c.store, st, requestIDOr(""), &expected); err != nil {
		return
	}

	payload := map[string]any{
		"type": "agent.usage", "stageId": stageID, "role": role,
		"inputTokens":  res.Usage.InputTokens,
		"outputTokens": res.Usage.OutputTokens,
		"totalTokens":  res.Usage.TotalTokens,
		"stageTotals": map[string]any{
			"inputTokens":  st.Usage.InputTokens,
			"outputTokens": st.Usage.OutputTokens,
			"costUsd":      st.Usage.CostUSD,
		},
	}
	if res.Cost != nil {
		payload["cost"] = map[string]any{"amount": res.Cost.Amount, "currency": res.Cost.Currency}
	}
	_ = c.srv.Notify(ipc.MethodEvent, payload)
}

// recordSessionRef 把会话信息写入阶段文档（best-effort，失败不影响会话本身）。
func (c *core) recordSessionRef(stageID int, role, agentID, nativeSessionID string) {
	unlock := c.stageLocks.Lock(stageID)
	defer unlock()

	st, err := workflow.Load(c.store, stageID)
	if err != nil {
		return
	}
	ref := &workflow.SessionRef{Agent: agentID, NativeSessionID: nativeSessionID}
	switch role {
	case RoleProducer:
		st.Sessions.Producer = ref
	case RoleReviewer:
		st.Sessions.Reviewer = ref
	case RoleVision:
		st.Sessions.Vision = ref
	default:
		return
	}
	expected := st.RevisionValue
	// requestId 必须按"阶段+角色"区分：同一个 requestId 会让第二次写入
	// 被幂等日志判为重复而**静默丢弃**——实测表现为 reviewer 会话从未写入
	// 阶段文档（producer 写了，reviewer 丢），断线恢复时找不到它。
	rid := projectstore.RequestID(fmt.Sprintf("record-session-%d-%s", stageID, role))
	_, _ = workflow.Save(context.Background(), c.store, st, rid, &expected)
}
