package main

import (
	"context"
	"fmt"
	"strings"

	"gameflow/internal/acpclient"
	"gameflow/internal/gate"
	"gameflow/internal/ipc"
	"gameflow/internal/vision"
	"gameflow/internal/workflow"
)

// vision/request：为某阶段的 L2 检查发起**独立视觉评审会话**（docs/03 §6.4）。
//
// 与 review/request 同构，但有两条视觉专属约束：
//  1. 必须由声明了 `promptCapabilities.image` 的 agent 执行——否则直接报错
//     （这是"视觉模型强制"从口号变成守卫的地方）；
//  2. 评审者要先看到**拼图**（contact sheet），而不是逐张图。
//
// 它不推进状态机：L2 结论在下次 gate/run 时被消费。
func (c *core) visionRequest(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}

	st, err := workflow.Load(c.store, p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}
	// 视觉验收的目的就是"让门禁能过"，所以只要阶段还没签署、也没在跑 agent，
	// 就应该允许补证据。硬拦成 gatable/reviewing 会让"L2 缺卡 → 门禁 error →
	// 状态不动 → 永远补不了卡"变成死锁（实测踩到过）。
	switch st.Status {
	case workflow.StatusSigned:
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "阶段已签署，如需重做请先 REOPEN"}
	case workflow.StatusRunning:
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "阶段正在运行，等这一轮结束后再做视觉验收"}
	}

	// 依赖门岗同样适用：视觉验收也是"推进阶段"的一步，
	// 不能绕过上游依赖（否则可以在阶段 3 未签署时就给阶段 6 做验收）。
	if derr := c.requireDeps(p.StageID); derr != nil {
		return nil, derr
	}

	// 该阶段声明的 L2 检查项
	reg := gate.DefaultRegistry().WithVision()
	var l2IDs []string
	for _, sp := range reg.For(p.StageID) {
		if sp.Layer == 2 {
			l2IDs = append(l2IDs, sp.ID)
		}
	}
	if len(l2IDs) == 0 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: fmt.Sprintf("阶段 %d 没有声明 L2 视觉检查项", p.StageID)}
	}
	if p.CheckID != "" {
		found := false
		for _, id := range l2IDs {
			if id == p.CheckID {
				found = true
			}
		}
		if !found {
			return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
				Message: "未知的 L2 检查项: " + p.CheckID}
		}
		l2IDs = []string{p.CheckID}
	}

	agentID := p.AgentID
	if agentID == "" {
		agentID = "mock"
	}
	c.mu.Lock()
	agent, ok := c.agents[agentID]
	c.mu.Unlock()
	if !ok {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "未知 agent: " + agentID}
	}

	// 硬规定：视觉评审必须由支持图像输入的 agent 完成。
	if !agent.Caps().PromptImage {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "agent " + agentID + " 未声明图像输入能力（promptCapabilities.image），不能做视觉验收"}
	}

	// 复用或新建视觉会话：**走 session/open 同一条路径**。
	// 早期在这里重复实现了一遍 OpenSession+bridge，但创建的会话在真实 agent 上
	// 表现异常（turn 直接 error/cancelled、零工具调用）；而走 sessionOpen 的
	// producer 会话一切正常。两边参数看起来一样，差异在细节里——
	// 与其并行维护两套，不如统一到一条已验证的路径。
	if _, err := c.sessionOpen(ctx, commandParams{
		StageID: p.StageID, AgentID: agentID, Role: RoleVision,
	}); err != nil {
		return nil, err
	}
	c.mu.Lock()
	sess := c.sessions[sessionKey(p.StageID, RoleVision)]
	c.mu.Unlock()
	if sess == nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError,
			Message: "视觉评审会话未能创建"}
	}

	var l2Specs []gate.Spec
	for _, sp := range reg.For(p.StageID) {
		if sp.Layer == 2 && (p.CheckID == "" || sp.ID == p.CheckID) {
			l2Specs = append(l2Specs, sp)
		}
	}
	prompt := visionPrompt(p.StageID, st, l2Specs)

	// 异步发起：与 session/prompt 保持一致。
	// 早期这里是同步调用 Prompt —— agent 的内部工具需要回调 Core 的 MCP/权限通道，
	// 而命令是 FIFO 处理的，同步等待会让后续命令（包括 agent 的回调）全部饿死，
	// 表现为"会话发了但完全没有输出、也没有工具调用"（实测踩到两轮）。
	go func(s *agentSession, text string) {
		res, perr := s.handle.Prompt(context.Background(), acpclient.PromptInput{
			Blocks: []acpclient.PromptBlock{{Kind: "text", Text: text}},
		})
		if perr != nil {
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "vision.failed", "stageId": s.stageID, "message": perr.Error(),
			})
			return
		}
		_ = res
		c.recordUsage(context.Background(), s.stageID, s.role, res)
	}(sess, prompt)

	// 收尾：读一次评分卡落盘情况（评审者可能已通过 MCP 提交）
	cards := vision.LoadCards(c.root, p.StageID, l2IDs)
	submitted := make([]string, 0, len(cards))
	for _, id := range l2IDs {
		if _, ok := cards[id]; ok {
			submitted = append(submitted, id)
		}
	}
	return map[string]any{
		"stageId":      p.StageID,
		"checkIds":     l2IDs,
		"submitted":    submitted,
		"stillWaiting": len(submitted) < len(l2IDs),
	}, nil
}

// visionPrompt 生成视觉评审契约。
//
// 按**具体检查项**给出证据路径与判断要点，而不是给一份通用套话：
// 早期版本固定让 agent 先跑 vision_sheet 拼图，但阶段 5/6 的证据就是单张图
// （流程图 / 剪影图），拼图反而让它对着一张无关的图打分（实测两轮都没提交）。
func visionPrompt(stageID int, st *workflow.Stage, specs []gate.Spec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "你是这条游戏生产线的**独立视觉评审者**，正在审查阶段 %d「%s」的视觉产出。\n\n", stageID, st.Name)
	b.WriteString("你的职责：只看图做判断，核对视觉质量是否达到该阶段的门禁要求。你不是产出者，不要修改产出。\n\n")

	b.WriteString("## 本阶段的视觉检查项与证据\n\n")
	for _, sp := range specs {
		fmt.Fprintf(&b, "### %s（%s）\n", sp.ID, sp.Title)
		paths := strings.Join(sp.Paths, "、")
		if paths == "" {
			paths = "（未声明路径）"
		}
		fmt.Fprintf(&b, "- 证据文件：%s\n", paths)
		fmt.Fprintf(&b, "- 判断要点：%s\n", visionFocus(sp.ID))
		fmt.Fprintf(&b, "- 提交时 checkId 用 %q\n\n", sp.ID)
	}

	b.WriteString("## 工作步骤\n\n")
	fmt.Fprintf(&b, "1. 用 \"read\" 类工具或 `gameflow_artifact_read` 查看上面的证据文件（图片可直接读）。\n")
	b.WriteString("2. 如果证据是多张小图、需要并排比较，可调用 `gameflow_vision_sheet` 拼图后再看；\n")
	b.WriteString("   如果证据本身就是一张图（如流程图、剪影图），**直接看它**，不要额外拼图。\n")
	b.WriteString("3. 如实给分，然后**必须**调用 `gameflow_vision_submit` 提交评分卡：\n")
	b.WriteString("   - dimensions：维度名 → 0..3 分（至少 2 个维度）\n")
	b.WriteString("   - anomalies：每条含 region、description、severity（P0/P1/P2）；P0 = 必须修\n\n")
	b.WriteString("判定规则（由引擎计算，你只需如实给分与列异常）：存在 P0 或任一维度 ≤1 即 FAIL。\n")
	b.WriteString("不要用自由文本写结论——**只认 gameflow_vision_submit**。\n")
	return b.String()
}

// visionFocus 返回某个 L2 检查项的判断要点（按 checkId 分发）。
func visionFocus(checkID string) string {
	switch {
	case strings.Contains(checkID, "flow.readable"):
		return "流程图是否可读：节点是否清晰可辨、连线/流向是否明确、文字是否可读、有无歧义"
	case strings.Contains(checkID, "silhouette"):
		return "剪影是否可区分：不同角色的轮廓是否一眼能区分（体型差异明显）、是否有名称标注、缩小后是否仍可辨认"
	case strings.Contains(checkID, "character.consistency"):
		return "角色一致性：定妆照/三视图/表情表/服装变体之间，五官、比例、配色是否稳定"
	case strings.Contains(checkID, "frame.continuity"):
		return "帧连续性：动作是否连贯、有无跳帧/滑步/肢体穿插"
	case strings.Contains(checkID, "scene.layers"):
		return "场景层次：前景/中景/背景是否分层清晰、有无视觉粘连"
	case strings.Contains(checkID, "contact_sheet"):
		return "Demo 拼图：关键节点（开局/战斗/Boss/结算）是否齐全、每张是否可读"
	}
	return "视觉质量是否达到该阶段要求：可读性、一致性、完整性"
}
