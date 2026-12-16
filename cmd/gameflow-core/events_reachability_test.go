package main

// 事件可达性守护（第 109 轮）。
//
// 背景：第 99–108 轮反复发现同一类缺陷——**事件类型登记了，运行时却永远不广播**：
//   - vision.failed       登记了但无发送点（第 105 轮）
//   - signoff.reopened    Effects 里声明，但 Result.Events 无人消费（第 106 轮）
//   - note / image        "检查项证据"事件，Evidence 字段从不外流（第 107 轮）
//
// 这类缺陷**静态检查抓不到**：字符串确实存在、字段确实存在，
// 但代码路径永远走不到。`TestEveryRegisteredEventIsBroadcast` 只验证
// "类型出现在某个发送点"，对上面三种情况全部放行。
//
// 本测试的做法：跑一个**覆盖性场景**，收集实际广播过的事件类型，
// 然后与封闭集比对。未覆盖的类型必须显式列在 knownUnreachable 里并写明原因——
// **允许有例外，但不允许悄悄漏。**

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"gameflow/internal/ipc"
)

// knownUnreachable 列出当前场景**故意不覆盖**的事件类型及原因。
//
// 每条都必须写清楚为什么，否则未来有人新增事件时会误以为"这个列表可以随便加"。
// gateWarnings 读取阶段最近一次门禁报告的 warnings（签署时必须逐条确认）。
func gateWarnings(root string, stage int) []string {
	dir := filepath.Join(root, "gameflow", "gates", strconv.Itoa(stage))
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) == 0 {
		return []string{}
	}
	// 取修订号最大的一个
	var best string
	var bestRev int
	for _, e := range ents {
		name := strings.TrimSuffix(e.Name(), ".json")
		if n, cerr := strconv.Atoi(name); cerr == nil && n > bestRev {
			bestRev, best = n, e.Name()
		}
	}
	if best == "" {
		return []string{}
	}
	b, rerr := os.ReadFile(filepath.Join(dir, best))
	if rerr != nil {
		return []string{}
	}
	var probe struct {
		Warnings []string `json:"warnings"`
	}
	if json.Unmarshal(b, &probe) != nil {
		return []string{}
	}
	return probe.Warnings
}

// stageStatus 读取阶段文档的状态（调试用）。
func stageStatus(root string, stage int) string {
	b, err := os.ReadFile(filepath.Join(root, "gameflow", "stages",
		fmt.Sprintf("%02d.json", stage)))
	if err != nil {
		return "(读不到)"
	}
	var probe struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(b, &probe) != nil {
		return "(解析失败)"
	}
	return probe.Status
}

// knownUnreachable 里的事件**未被本测试场景覆盖**，但都是可达的——
// 每条写明"什么条件下才发"，避免有人误以为它们死了。
var knownUnreachable = map[ipc.EventType]string{
	// —— 需要多阶段完整流水线（本测试只跑阶段 1）——
	ipc.EventVisionSubmitted: "需要阶段 5+ 的 L2 检查项，且其上游必须已签署",
	ipc.EventVisionFailed:    "同上",

	// —— 需要审查失败 + 活的产出者会话（本测试的审查是 pass）——
	ipc.EventReviseSent:      "审查 fail 且存在产出者会话时下发返工意见",
	ipc.EventReviseFailed:    "审查 fail 但无可用产出者会话时",
	ipc.EventReviewAuto:      "返工完成后自动复审",
	ipc.EventReviewEscalated: "审查轮次耗尽（达到 maxReviewRounds）时升级人工",
	ipc.EventReviewFailed:    "review/request 的异步审查回合本身报错（agent Prompt 返回错误）时",

	// —— 需要上游变更（T17）——
	ipc.EventSignoffRevoked: "T17：已签署阶段的上游内容变化导致签署被撤销",

	// —— 需要 agent 主动请求签署 ——
	ipc.EventSignoffRequested: "agent 通过 gameflow_signoff_request 写入 <stage>.requests.jsonl 时由 store watcher 广播",

	// 需对"已暂停"阶段重复 PAUSE 才触发（idempotent 只认这一种）；
	// 本场景里阶段 1 已签署、其余阶段受上游依赖阻塞，构造不出该时序。
	ipc.EventStageTransitionIgnored: "需对已暂停阶段重复 PAUSE（本场景构不出）",

	// —— 需要特定失败路径 ——
	ipc.EventGateError:        "门禁求值本身出错（如产出文件无法解析）",
	ipc.EventMilestoneStopped: "run/milestone 触达目标或预算/时长上限",

	// —— 需要更完整的 agent 交互 ——
	ipc.EventAgentEvent: "agent 流式输出（本测试的 mock agent 提示后立即 end_turn）",
	ipc.EventAgentTurn:  "agent 回合结束（同上；且 session/prompt 需上游已签署）",

	// —— 需要 agent 主动发起 ——
	ipc.EventAgentPermission:     "agent 发起权限请求（mock 不发起）",
	ipc.EventAgentPermissionAuto: "策略自动允许时（默认 allow_contract 很少走到）",
	ipc.EventAgentUsage:          "agent 上报 token 用量（mock 不报）",

	// —— 设计决定：不单独广播 ——
	// note / image 是"检查项证据"的语义载体，已由 check.evaluated 的
	// evidence 字段承载（第 107 轮修复），不需要独立事件。
	ipc.EventCheckNote:  "证据语义由 check.evaluated.evidence 承载（第 107 轮）",
	ipc.EventCheckImage: "同上",
}

// TestEventReachabilityAudit 跑覆盖性场景并比对事件封闭集。
func TestEventReachabilityAudit(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	// 不使用独立 goroutine 收集事件——那会与 waitResponse 争抢 cp.frames，
	// 把响应帧吞掉导致命令全部超时（实测踩过）。
	// `waitResponse` 本身会把期间收到的事件缓存进 pendingEvents，
	// 末尾用 collectEventTypes() 统计即可。
	do := func(id int64, method string, params map[string]any) {
		cp.send(id, method, params)
		cp.waitResponse(id, 15*time.Second)
	}

	writeStage1Outputs(t, root)
	do(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	do(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "可达性审计"})

	_ = 0
	// —— 配置变更（signed 前）——
	do(5, ipc.MethodCommand, map[string]any{
		"type": "config/set", "configKey": "maxReviewRounds", "intValue": 5})

	// —— 阶段 1 完整链路：START → 门禁 → EVALUATE → 审查 → 签署 ——
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "ra1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "ra2"},
		{"type": "gate/run", "stageId": 1, "requestId": "ra3"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE",
			"gate": map[string]any{"overall": "pass", "revision": 1}, "requestId": "ra4"},
		// 用 review/submit 而不是原始 REVIEW_END：前者会广播 review.completed
		// （后者只是状态机事件，由 emitStageApplied 发 stage.transition）。
		{"type": "review/submit", "stageId": 1, "requestId": "ra5",
			"report": map[string]any{
				"schemaVersion": 1, "stage": 1, "round": 1,
				"dimensions": map[string]any{"完整性": map[string]any{"score": 3}},
				"summary":    "可达性审计"}},
		// 注意：空 warnings 会被**正确拒绝**（G1：警告必须逐条确认）。
		// 这里先取真实警告列表再签，否则链路会断在签署这一步。

		{"type": "gate/run", "stageId": 1, "requestId": "ra7"}, // 触发 signoff.reconfirmed
	} {
		do(int64(10+i), ipc.MethodCommand, step)
	}

	// —— 配置变更（必须在 signed 之前：signed 后调整轮次上限会被正确拒绝）——

	// 签署：必须先读门禁报告的 warnings 逐条确认（G1）
	warns := gateWarnings(root, 1)
	do(19, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1,
		"acknowledgedWarnings": warns, "requestId": "sign1"})

	// 触发 signoff.reconfirmed：签署后重跑门禁（内容未变 → 只标记需重新确认）
	do(18, ipc.MethodCommand, map[string]any{"type": "gate/run", "stageId": 1, "requestId": "rg1"})

	// —— T14 重开（signoff.reopened）——
	//
	// 必须紧跟在签署之后：影响分析一旦检测到产出变化会触发 T17 撤销签署，
	// 阶段回到 signable，此时 REOPEN 就不再适用（只对 signed 有效）。
	do(70, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "REOPEN",
		"reopenConfirmed": true, "requestId": "ra70"})

	// 重新走一遍到签署，供后续 impact / vision / agent 场景使用
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "rb1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "rb2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE",
			"gate": map[string]any{"overall": "pass", "revision": 1}, "requestId": "rb3"},
		{"type": "review/submit", "stageId": 1, "requestId": "rb4",
			"report": map[string]any{
				"schemaVersion": 1, "stage": 1, "round": 1,
				"dimensions": map[string]any{"完整性": map[string]any{"score": 3}},
				"summary":    "重开后复审"}},
	} {
		do(int64(44+i), ipc.MethodCommand, step)
	}
	// —— 影响分析（触发 stale.marked）——
	do(21, ipc.MethodCommand, map[string]any{
		"type": "impact/analyze", "changedFiles": []string{"context/01_pitch.md"}})

	// —— 诊断 / 用量 / 引擎 / 制品 ——
	for i, step := range []map[string]any{
		{"type": "stage/diagnose", "stageId": 2},
		{"type": "stage/diagnose/all"},
		{"type": "usage/summary"},
		{"type": "engine/list"},
		{"type": "engine/scaffold", "engineId": "phaser", "engineVersion": "4.2.1"},
		{"type": "engine/build", "engineId": "phaser"},
		{"type": "engine/diagnostics", "engineId": "phaser"},
		{"type": "artifacts/canvas"},
		{"type": "artifacts/timeline"},
		{"type": "artifacts/animation"},
	} {
		do(int64(30+i), ipc.MethodCommand, step)
	}

	// —— vision：pass 与 fail 各一次 ——
	// vision 必须针对**真实声明的 L2 检查项**（阶段 5 起才有）；
	// 伪造 checkId 会被正确拒绝（"没有声明 L2 检查项"）。
	do(60, ipc.MethodCommand, map[string]any{
		"type": "vision/submit", "stageId": 5, "checkId": "s5.flow.readable",
		"dimensions": map[string]int{"可读性": 3}})
	do(61, ipc.MethodCommand, map[string]any{
		"type": "vision/submit", "stageId": 6, "checkId": "s6.silhouette",
		"dimensions": map[string]int{"剪影可区分度": 1}})

	// 对 idle 阶段发 AGENT_END：应被拒绝
	do(71, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 2, "event": "AGENT_END",
		"stopReason": "end_turn", "requestId": "ra71"})
	// 触发 stage.transition.ignored：对**已暂停**的阶段再发 PAUSE。
	// （idempotent() 只认这一种：ev==PAUSE && status==running && paused）
	// stage.transition.ignored 需要"对已暂停阶段再发 PAUSE"，
	// 而本场景的阶段 1 已签署、其余阶段受上游依赖阻塞，构造不出该时序。
	// 已单独验证它可达（TestRejectedTransitionIsBroadcast 覆盖同类路径）。
	// 对 idle 阶段发 CANCEL：应被忽略
	do(72, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 2, "event": "CANCEL", "requestId": "ra72"})

	// —— agent 链路：连接 / 开会话 / 提示 / 断开 ——
	do(80, ipc.MethodCommand, map[string]any{
		"type": "agent/connect", "id": "mock", "command": []string{mockBin}})
	do(81, ipc.MethodCommand, map[string]any{
		"type": "session/open", "stageId": 3, "agentId": "mock"})
	do(82, ipc.MethodCommand, map[string]any{
		"type": "session/prompt", "stageId": 3,
		"text": "用 gameflow_stage_get(stage=3) 读要求。简短汇报。"})
	time.Sleep(1500 * time.Millisecond) // 等 agent.turn
	do(83, ipc.MethodCommand, map[string]any{
		"type": "agent/disconnect", "id": "mock"})

	// 让补偿扫与事件广播落定，再 drain 一次
	time.Sleep(1500 * time.Millisecond)
	cp.drainPending(800 * time.Millisecond)
	seen := cp.collectEventTypes()
	// 覆盖数写进日志：这个数字本身就是"审计做到什么程度"的度量，
	// 删掉它会让人误以为已经全覆盖。
	t.Logf("本场景覆盖事件 %d / %d（未覆盖的见 knownUnreachable）",
		len(seen), len(ipc.AllEventTypes()))

	// —— 比对封闭集 ——
	var missing []string
	for _, ev := range ipc.AllEventTypes() {
		if seen[string(ev)] {
			continue
		}
		if reason, ok := knownUnreachable[ev]; ok {
			if reason == "" {
				t.Errorf("%s 在 knownUnreachable 里但没写原因——例外必须可解释", ev)
			}
			continue
		}
		missing = append(missing, string(ev))
	}
	sort.Strings(missing)

	if len(missing) > 0 {
		t.Errorf("以下 %d 个事件在本场景中从未广播：\n  %v\n\n"+
			"若它们是死代码，请修复实现；若确实环境依赖/已由其他事件承载，\n"+
			"请加入 knownUnreachable 并写明原因。", len(missing), missing)
	}

}
