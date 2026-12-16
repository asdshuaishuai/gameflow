package main

import (
	"context"
	"fmt"

	"gameflow/internal/acpclient"
	"gameflow/internal/ipc"
	"gameflow/internal/workflow"
)

// sessionRecover 恢复一个阶段的会话（docs/03 §7.3、docs/07 M2 交付项）。
//
// 场景：agent 进程被杀 / 崩溃 / 重启后，Core 内存里的会话句柄失效。
// 阶段文档里存了原来的 agent 与 nativeSessionId（sessions 字段），
// 只要新连上的 agent 支持 sessionResume，就能续接原会话——
// **对话上下文不丢**，agent 知道之前做到哪了。
//
// 不支持 resume 时明确报告"重建了空会话"，而不是假装续接成功。
func (c *core) sessionRecover(ctx context.Context, p commandParams) (any, error) {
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

	st, err := workflow.Load(c.store, p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}

	// 已有的内存会话仍然有效？那就不必恢复
	c.mu.Lock()
	if existing := c.sessions[sessionKey(p.StageID, role)]; existing != nil {
		c.mu.Unlock()
		return map[string]any{
			"recovered": true, "reusedLive": true, "role": role,
			"sessionId": existing.handle.SessionID(),
			"message":   "内存中的会话仍然有效，无需恢复",
		}, nil
	}
	c.mu.Unlock()

	// 找出存盘的原会话信息
	var ref *workflow.SessionRef
	switch role {
	case RoleProducer:
		ref = st.Sessions.Producer
	case RoleReviewer:
		ref = st.Sessions.Reviewer
	case RoleVision:
		ref = st.Sessions.Vision
	}
	if ref == nil || ref.NativeSessionID == "" {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: fmt.Sprintf("阶段 %d 的 %s 会话没有存盘记录，无法恢复（用 session/open 新建）",
				p.StageID, role)}
	}

	agentID := p.AgentID
	if agentID == "" {
		agentID = ref.Agent
	}
	if agentID == "" {
		agentID = c.agentForRole(role)
	}
	c.mu.Lock()
	agent, ok := c.agents[agentID]
	c.mu.Unlock()
	if !ok {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "agent 未连接: " + agentID + "（先 agent/connect）"}
	}

	in := acpclient.ResumeSessionInput{Cwd: c.root, SessionID: ref.NativeSessionID}
	if c.toolsBin != "" {
		in.MCPServers = []acpclient.MCPServerConfig{{
			Name: "gameflow", Command: c.toolsBin, Args: []string{"--project", c.root},
		}}
	}

	handle, rerr := agent.ResumeSession(ctx, in)
	if rerr != nil {
		// 不支持 resume 或续接失败：明确降级为新建会话，并如实报告
		if _, oerr := c.sessionOpen(ctx, commandParams{
			StageID: p.StageID, AgentID: agentID, Role: role,
		}); oerr != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInternalError,
				Message: "续接失败且无法新建会话: " + oerr.Error()}
		}
		rev := c.bump()
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type": string(ipc.EventSessionOpened), "revision": rev,
			"stageId": p.StageID, "role": role, "recovered": false,
			"reason": rerr.Error(),
		})
		return map[string]any{
			"recovered": false, "role": role, "agentId": agentID,
			"reason":  rerr.Error(),
			"message": "agent 不支持续接，已新建空会话（之前的对话上下文丢失）",
		}, nil
	}

	sess := &agentSession{stageID: p.StageID, role: role, agentID: agentID, handle: handle}
	c.mu.Lock()
	c.sessions[sessionKey(p.StageID, role)] = sess
	c.mu.Unlock()
	c.startSessionBridge(sess)

	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": string(ipc.EventSessionOpened), "revision": rev,
		"stageId": p.StageID, "role": role, "recovered": true,
	})
	return map[string]any{
		"recovered": true, "role": role, "agentId": agentID,
		"sessionId": handle.SessionID(),
		"message":   "已续接原会话，对话上下文保留",
	}, nil
}

// sessionStatus 报告各阶段会话的健康状况（"哪些会话断了"）。
func (c *core) sessionStatus(ctx context.Context) (any, error) {
	type row struct {
		Stage     int    `json:"stage"`
		Role      string `json:"role"`
		Agent     string `json:"agent"`
		NativeID  string `json:"nativeSessionId,omitempty"`
		Live      bool   `json:"live"`
		Resumable bool   `json:"resumable"`
	}
	var rows []row
	roles := []string{RoleProducer, RoleReviewer, RoleVision}
	for i := 1; i <= 10; i++ {
		st, err := workflow.Load(c.store, i)
		if err != nil {
			continue
		}
		for _, role := range roles {
			var ref *workflow.SessionRef
			switch role {
			case RoleProducer:
				ref = st.Sessions.Producer
			case RoleReviewer:
				ref = st.Sessions.Reviewer
			case RoleVision:
				ref = st.Sessions.Vision
			}
			c.mu.Lock()
			live := c.sessions[sessionKey(i, role)] != nil
			c.mu.Unlock()
			if ref == nil && !live {
				continue
			}
			r := row{Stage: i, Role: role, Live: live}
			if ref != nil {
				r.Agent = ref.Agent
				r.NativeID = ref.NativeSessionID
			}
			if r.Agent != "" {
				c.mu.Lock()
				if a, ok := c.agents[r.Agent]; ok {
					r.Resumable = a.Caps().SessionResume
				}
				c.mu.Unlock()
			}
			rows = append(rows, r)
		}
	}
	return map[string]any{"sessions": rows}, nil
}
