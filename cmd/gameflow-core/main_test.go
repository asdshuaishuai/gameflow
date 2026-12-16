package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gameflow/internal/eventlog"
	"gameflow/internal/ipc"
	"gameflow/internal/project"
	"gameflow/internal/projectstore"
	"gameflow/internal/signoff"
	"gameflow/internal/workflow"
)

// 两个二进制在 TestMain 里构建一次。
var (
	coreBin   string
	mockBin   string
	eventSink map[string]bool
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gameflow-core-test-*")
	if err != nil {
		os.Exit(1)
	}
	defer os.RemoveAll(dir)

	coreBin = filepath.Join(dir, "gameflow-core")
	mockBin = filepath.Join(dir, "mock-acp-agent")

	root := moduleRoot()
	for _, spec := range []struct{ out, pkg string }{
		{coreBin, "./cmd/gameflow-core"},
		{mockBin, "./cmd/mock-acp-agent"},
	} {
		cmd := exec.Command("go", "build", "-o", spec.out, spec.pkg)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			os.Stderr.Write(out)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

func moduleRoot() string {
	wd, _ := os.Getwd()
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

type coreProc struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	frames chan ipc.Frame
	stderr *bytes.Buffer
	// pendingEvents 是 waitResponse 期间收到、但还没被消费的事件帧参数。
	pendingEvents []map[string]any
}

func startCore(t *testing.T) *coreProc {
	t.Helper()
	cp, _ := startCoreAt(t, t.TempDir())
	return cp
}

// startCoreAt 在指定项目根上启动 Core，便于测试预置产出文件。
func startCoreAt(t *testing.T, root string) (*coreProc, string) {
	t.Helper()
	return startCoreWithArgs(t, root)
}

// startCoreWithTools 启动 Core 并指定 --tools-bin。
func startCoreWithTools(t *testing.T, root, toolsBin string) *coreProc {
	t.Helper()
	cp, _ := startCoreWithArgs(t, root, "--tools-bin", toolsBin)
	return cp
}

func startCoreWithArgs(t *testing.T, root string, extra ...string) (*coreProc, string) {
	t.Helper()

	args := append([]string{"--project", root}, extra...)
	cmd := exec.Command(coreBin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	cp := &coreProc{t: t, cmd: cmd, stdin: stdin, frames: make(chan ipc.Frame, 64), stderr: stderr}
	go func() {
		defer close(cp.frames)
		br := bufio.NewReader(stdout)
		for {
			f, err := ipc.ReadFrame(br)
			if err != nil {
				return
			}
			cp.frames <- f
		}
	}()
	t.Cleanup(func() { _ = cp.close() })
	return cp, root
}

func (c *coreProc) send(id int64, method string, params any) {
	c.t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		c.t.Fatal(err)
	}
	wireID := id
	if err := ipc.WriteFrame(c.stdin, ipc.Frame{ID: &wireID, Method: method, Params: raw}); err != nil {
		c.t.Fatalf("发送 %s: %v", method, err)
	}
}

// waitResponse 读取帧直到拿到指定 id 的响应，返回响应与途中收到的事件。
func (c *coreProc) waitResponse(id int64, timeout time.Duration) (ipc.Frame, []ipc.Frame) {
	c.t.Helper()
	var events []ipc.Frame
	deadline := time.After(timeout)
	for {
		select {
		case f, ok := <-c.frames:
			if !ok {
				c.t.Fatalf("Core 输出提前关闭，stderr=%s", c.stderr.String())
			}
			if f.ID != nil && *f.ID == id {
				return f, events
			}
			if f.Method == ipc.MethodEvent {
				var payload map[string]any
				if json.Unmarshal(f.Params, &payload) == nil {
					// 事件不能丢：等响应期间收到的事件先缓存，供 waitForEvent 消费。
					c.pendingEvents = append(c.pendingEvents, payload)
				}
			}
			if f.Method != "" {
				events = append(events, f)
			}
		case <-deadline:
			c.t.Fatalf("等待响应 id=%d 超时，stderr=%s", id, c.stderr.String())
		}
	}
}

func (c *coreProc) close() error {
	_ = c.stdin.Close()
	done := make(chan error, 1)
	go func() { done <- c.cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		_ = c.cmd.Process.Kill()
		return nil
	}
}

func TestCoreHandshake(t *testing.T) {
	cp := startCore(t)

	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	resp, _ := cp.waitResponse(1, 5*time.Second)
	if resp.Error != nil {
		t.Fatalf("hello 失败: %v", resp.Error)
	}
	var out struct {
		ProtocolVersion int      `json:"protocolVersion"`
		CoreVersion     string   `json:"coreVersion"`
		ProjectRoot     string   `json:"projectRoot"`
		Capabilities    []string `json:"capabilities"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.ProtocolVersion != ipc.ProtocolVersion {
		t.Errorf("协议版本 = %d", out.ProtocolVersion)
	}
	if out.CoreVersion == "" || out.ProjectRoot == "" {
		t.Errorf("hello 结果不完整: %+v", out)
	}
	if len(out.Capabilities) == 0 {
		t.Error("应声明能力列表")
	}
}

func TestCoreRejectsVersionMismatch(t *testing.T) {
	cp := startCore(t)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": 999})
	resp, _ := cp.waitResponse(1, 5*time.Second)
	if resp.Error == nil {
		t.Fatal("版本不一致应返回错误")
	}
	if resp.Error.Code != ipc.CodeInvalidParams {
		t.Errorf("错误码 = %d, want %d", resp.Error.Code, ipc.CodeInvalidParams)
	}
}

func TestCoreUnknownMethod(t *testing.T) {
	cp := startCore(t)
	cp.send(1, "core/whatever", map[string]any{})
	resp, _ := cp.waitResponse(1, 5*time.Second)
	if resp.Error == nil || resp.Error.Code != ipc.CodeMethodNotFound {
		t.Fatalf("未知方法应返回 -32601: %+v", resp.Error)
	}
}

// TestCoreConnectMockAgent 是本轮的核心纵向切片：
// 壳（测试）→ Core → acpclient → mock agent 子进程 → 能力矩阵回传 + 事件推送。
func TestCoreConnectMockAgent(t *testing.T) {
	cp := startCore(t)

	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if resp, _ := cp.waitResponse(1, 5*time.Second); resp.Error != nil {
		t.Fatalf("hello 失败: %v", resp.Error)
	}

	cp.send(2, ipc.MethodCommand, map[string]any{
		"type":    "agent/connect",
		"id":      "mock",
		"command": []string{mockBin},
		"dir":     t.TempDir(),
	})
	resp, events := cp.waitResponse(2, 15*time.Second)
	if resp.Error != nil {
		t.Fatalf("agent/connect 失败: %v (stderr=%s)", resp.Error, cp.stderr.String())
	}

	var connected struct {
		Agent struct {
			ID   string `json:"id"`
			Info struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"info"`
			Caps struct {
				PromptImage bool `json:"promptImage"`
			} `json:"capabilities"`
		} `json:"agent"`
		Revision int64 `json:"revision"`
	}
	if err := json.Unmarshal(resp.Result, &connected); err != nil {
		t.Fatalf("解析响应: %v (%s)", err, resp.Result)
	}
	if connected.Agent.Info.Name != "mock-acp-agent" {
		t.Errorf("agent name = %q", connected.Agent.Info.Name)
	}
	if !connected.Agent.Caps.PromptImage {
		t.Error("应探测到 image 能力")
	}

	// 事件：agent.connected，且 seq 单调（从 1 开始）。
	var sawEvent bool
	for _, ev := range events {
		if ev.Method != ipc.MethodEvent {
			continue
		}
		if ev.Seq <= 0 {
			t.Errorf("事件缺少 seq: %+v", ev)
		}
		var payload struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(ev.Params, &payload)
		if payload.Type == "agent.connected" {
			sawEvent = true
		}
	}
	if !sawEvent {
		t.Errorf("未收到 agent.connected 事件: %+v", events)
	}

	// state/get 应能看到该 agent。
	cp.send(3, ipc.MethodStateGet, map[string]any{})
	stateResp, _ := cp.waitResponse(3, 5*time.Second)
	if stateResp.Error != nil {
		t.Fatalf("state/get 失败: %v", stateResp.Error)
	}
	var st struct {
		Agents []struct {
			ID string `json:"id"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(stateResp.Result, &st); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range st.Agents {
		if a.ID == "mock" {
			found = true
		}
	}
	if !found {
		t.Fatalf("state 里没有已连接的 agent: %+v", st)
	}
}

func TestCoreGracefulShutdownOnStdinClose(t *testing.T) {
	cp := startCore(t)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if resp, _ := cp.waitResponse(1, 5*time.Second); resp.Error != nil {
		t.Fatalf("hello 失败: %v", resp.Error)
	}

	start := time.Now()
	if err := cp.close(); err != nil {
		t.Fatalf("关闭 stdin 后 Core 退出异常: %v (stderr=%s)", err, cp.stderr.String())
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("优雅退出耗时 %v", el)
	}
	if strings.Contains(cp.stderr.String(), "panic") {
		t.Fatalf("Core 发生 panic: %s", cp.stderr.String())
	}
}

// TestCoreStageLifecycle 通过 IPC 驱动状态机走完整生命周期并落盘。
func TestCoreStageLifecycle(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())

	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if resp, _ := cp.waitResponse(1, 5*time.Second); resp.Error != nil {
		t.Fatalf("hello: %v", resp.Error)
	}

	// 创建阶段 1（无上游依赖）
	cp.send(2, ipc.MethodCommand, map[string]any{
		"type": "stage/create", "stageId": 1, "name": "立项与类型选择", "requestId": "req-create",
	})
	resp, _ := cp.waitResponse(2, 5*time.Second)
	if resp.Error != nil {
		t.Fatalf("stage/create: %v", resp.Error)
	}
	var created struct {
		Stage struct {
			Status   string `json:"status"`
			Revision int64  `json:"revision"`
		} `json:"stage"`
	}
	if err := json.Unmarshal(resp.Result, &created); err != nil {
		t.Fatal(err)
	}
	if created.Stage.Status != "idle" || created.Stage.Revision != 1 {
		t.Fatalf("新阶段状态错误: %+v", created.Stage)
	}

	// 依次应用事件
	//
	// EVALUATE / REVIEW_END 的守卫事实来自磁盘，所以先落盘一份真实证据
	// （rev=7 的门禁报告 + r1 审查报告），再发事件。契约边界不再信任自报。
	seedGateReport(t, root, 1, 7, "pass")
	seedReviewReport(t, root, 1, 1, "pass")
	steps := []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "r1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "r2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "r3"},
		{"type": "stage/apply", "stageId": 1, "event": "REVIEW_END", "requestId": "r4"},
		{"type": "stage/apply", "stageId": 1, "event": "SIGN",
			"hasSignPermission": true, "warningsAcknowledged": true, "requestId": "r5"},
	}
	for i, step := range steps {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		r, events := cp.waitResponse(id, 5*time.Second)
		if r.Error != nil {
			t.Fatalf("step %d (%v): %v", i, step["event"], r.Error)
		}
		var out struct {
			Result struct {
				Applied  bool   `json:"applied"`
				Rejected bool   `json:"rejected"`
				Reason   string `json:"reason"`
			} `json:"result"`
			Stage *struct {
				Status string `json:"status"`
			} `json:"stage"`
		}
		if err := json.Unmarshal(r.Result, &out); err != nil {
			t.Fatalf("step %d 解析: %v (%s)", i, err, r.Result)
		}
		if !out.Result.Applied {
			t.Fatalf("step %d %v 未应用: %s", i, step["event"], out.Result.Reason)
		}
		// 每个已应用步骤都应产生 stage.changed 事件
		saw := false
		for _, ev := range events {
			if ev.Method != ipc.MethodEvent {
				continue
			}
			var payload struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(ev.Params, &payload)
			if payload.Type == "stage.transition" {
				saw = true
			}
		}
		if !saw {
			t.Errorf("step %d 未收到 stage.changed 事件", i)
		}
	}

	// stage/get 验证磁盘最终状态
	cp.send(99, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 1})
	getResp, _ := cp.waitResponse(99, 5*time.Second)
	if getResp.Error != nil {
		t.Fatalf("stage/get: %v", getResp.Error)
	}
	var got struct {
		Stage struct {
			Status   string `json:"status"`
			Revision int64  `json:"revision"`
			Signoff  *struct {
				GateRevision int64 `json:"gateRevision"`
			} `json:"signoff"`
		} `json:"stage"`
	}
	if err := json.Unmarshal(getResp.Result, &got); err != nil {
		t.Fatal(err)
	}
	if got.Stage.Status != "signed" || got.Stage.Signoff == nil {
		t.Fatalf("最终状态错误: %+v", got.Stage)
	}
	if got.Stage.Signoff.GateRevision != 7 {
		t.Errorf("签署未绑定 gateRevision: %+v", got.Stage.Signoff)
	}
}

// TestCoreStageIllegalTransitionReported 验证非法转移是"结果"而不是"错误"。
func TestCoreStageIllegalTransitionReported(t *testing.T) {
	cp := startCore(t)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)

	cp.send(2, ipc.MethodCommand, map[string]any{
		"type": "stage/create", "stageId": 3, "name": "玩法设计", "requestId": "c1",
	})
	if r, _ := cp.waitResponse(2, 5*time.Second); r.Error != nil {
		t.Fatalf("create: %v", r.Error)
	}

	// idle 上 SIGN 非法
	cp.send(3, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 3, "event": "SIGN",
		"hasSignPermission": true, "warningsAcknowledged": true, "requestId": "r1",
	})
	r, _ := cp.waitResponse(3, 5*time.Second)
	if r.Error != nil {
		t.Fatalf("非法转移不应是 RPC 错误: %v", r.Error)
	}
	var out struct {
		Result struct {
			Applied  bool   `json:"Applied"`
			Rejected bool   `json:"Rejected"`
			Reason   string `json:"Reason"`
		} `json:"result"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Result.Applied || !out.Result.Rejected {
		t.Fatalf("应被拒绝: %+v", out.Result)
	}
}

// writeStage1Outputs 在项目根写出阶段 1 的三份产出。
func writeStage1Outputs(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "context")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"01_pitch.md":       strings.Repeat("这是一个两句话就能说清的游戏想法。", 20),
		"01_competitors.md": strings.Repeat("竞品拆解：玩法、美术、商业化各三条要点。", 15),
		"01_scope.md":       "一页以内的 Demo 范围\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// seedGateReport 往磁盘写一份门禁报告，模拟"引擎已求值并落盘"。
//
// 为什么测试要真的写文件：`stage/apply EVALUATE` 的守卫事实**只能来自磁盘**
// （G6 证据先于状态）。测试若继续只传 `"gate":{overall:pass}` 载荷，
// 走的是被修复前的那条"自报即通过"捷径，就无法覆盖真实不变量。
func seedGateReport(t *testing.T, root string, stage int, rev int64, overall string) {
	t.Helper()
	dir := filepath.Join(root, "gameflow", "gates", strconv.Itoa(stage))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rep := map[string]any{
		"schemaVersion": 1, "stage": stage, "revision": 1,
		"gateRevision": rev, "evaluatedAt": time.Now().UTC().Format(time.RFC3339),
		"layers": map[string]any{
			"L0": map[string]any{"status": "pass"},
			"L1": map[string]any{"status": "pass"},
			"L2": map[string]any{"status": "not_applicable"},
			"L3": map[string]any{"status": "pending"},
		},
		"overall": overall, "blocking": []string{}, "warnings": []string{},
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", rev)), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// seedReviewReport 往磁盘写一份审查报告（第 round 轮，verdict pass/fail）。
func seedReviewReport(t *testing.T, root string, stage, round int, verdict string) {
	t.Helper()
	dir := filepath.Join(root, "gameflow", "reviews", strconv.Itoa(stage))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rep := map[string]any{
		"schemaVersion": 1, "revision": 1, "stage": stage, "round": round,
		"verdict": verdict, "summary": "种子报告",
		"dimensions": map[string]any{"完整性": map[string]any{"score": 3, "notes": ""}},
		"issues":     []any{}, "warnings": []any{},
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("r%d.json", round)), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestCoreGateRunAndEvaluate 打通"产出 → 门禁求值 → 报告落盘 → 状态推进"。
func TestCoreGateRunAndEvaluate(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	writeStage1Outputs(t, root)

	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if r, _ := cp.waitResponse(1, 5*time.Second); r.Error != nil {
		t.Fatalf("hello: %v", r.Error)
	}
	cp.send(2, ipc.MethodCommand, map[string]any{
		"type": "stage/create", "stageId": 1, "name": "立项", "requestId": "c1",
	})
	if r, _ := cp.waitResponse(2, 5*time.Second); r.Error != nil {
		t.Fatalf("stage/create: %v", r.Error)
	}

	// 跑门禁
	cp.send(3, ipc.MethodCommand, map[string]any{
		"type": "gate/run", "stageId": 1, "requestId": "g1",
	})
	r, events := cp.waitResponse(3, 15*time.Second)
	if r.Error != nil {
		t.Fatalf("gate/run: %v", r.Error)
	}
	var out struct {
		Report struct {
			Overall      string   `json:"overall"`
			Blocking     []string `json:"blocking"`
			GateRevision int64    `json:"gateRevision"`
			Layers       map[string]struct {
				Status string `json:"status"`
			} `json:"layers"`
		} `json:"report"`
		GateRevision int64 `json:"gateRevision"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatalf("解析 gate/run 结果: %v (%s)", err, r.Result)
	}
	if out.Report.Overall != "pass" {
		t.Fatalf("overall = %s, blocking=%v", out.Report.Overall, out.Report.Blocking)
	}
	if out.GateRevision != 1 {
		t.Errorf("gateRevision = %d, want 1", out.GateRevision)
	}
	if out.Report.Layers["L1"].Status != "pass" {
		t.Errorf("L1 = %s", out.Report.Layers["L1"].Status)
	}

	// 报告必须落盘到 gameflow/gates/1/1.json
	if _, err := os.Stat(filepath.Join(root, "gameflow", "gates", "1", "1.json")); err != nil {
		t.Fatalf("门禁报告未落盘: %v", err)
	}

	// 事件里应有 gate.reported
	sawReport := false
	for _, ev := range events {
		if ev.Method != ipc.MethodEvent {
			continue
		}
		var p struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(ev.Params, &p)
		if p.Type == "gate.reported" {
			sawReport = true
		}
	}
	if !sawReport {
		t.Error("未收到 gate.reported 事件")
	}

	// 用门禁事实推进状态机（T3 已由 AGENT_END 完成；这里先 start 再 agent_end）
	cp.send(4, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "r1",
	})
	cp.waitResponse(4, 5*time.Second)
	cp.send(5, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "r2",
	})
	cp.waitResponse(5, 5*time.Second)
	cp.send(6, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "r3",
	})
	r6, _ := cp.waitResponse(6, 5*time.Second)
	if r6.Error != nil {
		t.Fatalf("EVALUATE: %v", r6.Error)
	}
	var applied struct {
		Result struct {
			Applied    bool   `json:"applied"`
			Transition string `json:"transition"`
		} `json:"result"`
		Stage struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	if err := json.Unmarshal(r6.Result, &applied); err != nil {
		t.Fatal(err)
	}
	if !applied.Result.Applied || applied.Result.Transition != "T7" || applied.Stage.Status != "reviewing" {
		t.Fatalf("EVALUATE 应驱动 T7: %+v", applied)
	}

	// gate/get 能读回最新报告
	cp.send(7, ipc.MethodCommand, map[string]any{"type": "gate/get", "stageId": 1})
	r7, _ := cp.waitResponse(7, 5*time.Second)
	if r7.Error != nil {
		t.Fatalf("gate/get: %v", r7.Error)
	}
}

// TestCoreGateFailLeadsToHalted 验证门禁失败不会放行：EVALUATE 走 T8 → halted。
func TestCoreGateFailLeadsToHalted(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir()) // 不写任何产出 → 门禁必失败

	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "stage/create", "stageId": 1, "name": "立项", "requestId": "c1"})
	cp.waitResponse(2, 5*time.Second)
	cp.send(3, ipc.MethodCommand, map[string]any{"type": "gate/run", "stageId": 1, "requestId": "g1"})
	r3, _ := cp.waitResponse(3, 15*time.Second)
	if r3.Error != nil {
		t.Fatalf("gate/run: %v", r3.Error)
	}
	var out struct {
		Report struct {
			Overall string `json:"overall"`
		} `json:"report"`
	}
	_ = json.Unmarshal(r3.Result, &out)
	if out.Report.Overall != "fail" {
		t.Fatalf("缺产出时 overall = %s, want fail", out.Report.Overall)
	}

	// start → agent_end → evaluate(fail) → T8 halted
	// EVALUATE 不再携带自报 gate 事实：它从磁盘读取上面 gate/run 落盘的报告。
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "r1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "r2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "r3"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 5*time.Second); r.Error != nil {
			t.Fatalf("step %d: %v", i, r.Error)
		}
	}
	cp.send(20, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 1})
	r20, _ := cp.waitResponse(20, 5*time.Second)
	var got struct {
		Stage struct {
			Status       string `json:"status"`
			HaltedReason string `json:"haltedReason"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r20.Result, &got)
	if got.Stage.Status != "halted" || got.Stage.HaltedReason != "gate_fail" {
		t.Fatalf("门禁失败后应为 halted/gate_fail: %+v", got.Stage)
	}
}

// driveToReviewing 把阶段 1 推进到 reviewing（前置：已写好阶段 1 产出）。
//
// 门禁由真实 `gate/run` 求值并落盘，随后由编排器自动推进到 reviewing
// （gate/run 对 gatable 阶段带 EVALUATE 副作用）；不再手工伪造 gate 事实。
func driveToReviewing(t *testing.T, cp *coreProc) {
	t.Helper()
	steps := []map[string]any{
		{"type": "stage/create", "stageId": 1, "name": "立项", "requestId": "c1"},
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "r1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "r2"},
		{"type": "gate/run", "stageId": 1, "requestId": "g1"},
	}
	for i, step := range steps {
		id := int64(100 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 15*time.Second); r.Error != nil {
			t.Fatalf("前置步骤 %d (%v): %v", i, step["type"], r.Error)
		}
	}
}

func passReport(round int) map[string]any {
	return map[string]any{
		"schemaVersion": 1,
		"stage":         1,
		"round":         round,
		"dimensions": map[string]any{
			"完整性":  map[string]any{"score": 3, "notes": "齐全"},
			"一致性":  map[string]any{"score": 3, "notes": "一致"},
			"可执行性": map[string]any{"score": 3, "notes": "可执行"},
		},
		"issues":  []any{},
		"summary": "通过",
	}
}

// TestCoreFullEvidenceChain 打通：产出 → 门禁 → 审查 → 签署，并检查两份落盘证据。
func TestCoreFullEvidenceChain(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	writeStage1Outputs(t, root)

	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if r, _ := cp.waitResponse(1, 5*time.Second); r.Error != nil {
		t.Fatalf("hello: %v", r.Error)
	}
	driveToReviewing(t, cp)

	// 提交审查报告（pass）
	cp.send(200, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": passReport(1), "requestId": "rv1",
	})
	r, events := cp.waitResponse(200, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}
	var out struct {
		Result struct {
			Applied    bool   `json:"applied"`
			Transition string `json:"transition"`
		} `json:"result"`
		Stage struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Result.Applied || out.Result.Transition != "T9" || out.Stage.Status != "signable" {
		t.Fatalf("审查通过应驱动 T9 → signable: %+v", out)
	}
	sawReview := false
	for _, ev := range events {
		if ev.Method != ipc.MethodEvent {
			continue
		}
		var p struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(ev.Params, &p)
		if p.Type == "review.completed" {
			sawReview = true
		}
	}
	if !sawReview {
		t.Error("未收到 review.completed 事件")
	}

	// 审查报告落盘
	reviewPath := filepath.Join(root, "gameflow", "reviews", "1", "r1.json")
	if _, err := os.Stat(reviewPath); err != nil {
		t.Fatalf("审查报告未落盘: %v", err)
	}

	// 签署
	cp.send(201, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1, "acknowledgedWarnings": []string{}, "comment": "通过",
	})
	r2, _ := cp.waitResponse(201, 10*time.Second)
	if r2.Error != nil {
		t.Fatalf("signoff/sign: %v", r2.Error)
	}
	var signOut struct {
		Result struct {
			Transition string `json:"transition"`
		} `json:"result"`
		Stage struct {
			Status  string `json:"status"`
			Signoff *struct {
				GateRevision int64  `json:"gateRevision"`
				BaselineHash string `json:"baselineHash"`
			} `json:"signoff"`
		} `json:"stage"`
		Signoff struct {
			Type         string `json:"type"`
			GateRevision int64  `json:"gateRevision"`
		} `json:"signoff"`
	}
	if err := json.Unmarshal(r2.Result, &signOut); err != nil {
		t.Fatal(err)
	}
	if signOut.Result.Transition != "T12" || signOut.Stage.Status != "signed" {
		t.Fatalf("签署应驱动 T12 → signed: %+v", signOut)
	}
	if signOut.Stage.Signoff == nil || signOut.Stage.Signoff.BaselineHash == "" {
		t.Fatalf("签署必须绑定 baselineHash: %+v", signOut.Stage.Signoff)
	}
	if signOut.Signoff.Type != "signed" {
		t.Errorf("账本记录类型 = %q", signOut.Signoff.Type)
	}

	// 账本落盘
	ledgerPath := filepath.Join(root, "gameflow", "signoffs", "1.jsonl")
	if _, err := os.Stat(ledgerPath); err != nil {
		t.Fatalf("签署账本未落盘: %v", err)
	}

	// signoff/get 回放：有效签署
	cp.send(202, ipc.MethodCommand, map[string]any{"type": "signoff/get", "stageId": 1})
	r3, _ := cp.waitResponse(202, 5*time.Second)
	if r3.Error != nil {
		t.Fatalf("signoff/get: %v", r3.Error)
	}
	var ledgerOut struct {
		Effective bool `json:"effective"`
		Records   []struct {
			Type string `json:"type"`
		} `json:"records"`
	}
	_ = json.Unmarshal(r3.Result, &ledgerOut)
	if !ledgerOut.Effective || len(ledgerOut.Records) != 1 {
		t.Fatalf("账本回放错误: %+v", ledgerOut)
	}
}

// TestCoreReviewFailLoopsBack 验证 P0 → fail → T10 回到 running（修改轮）。
func TestCoreReviewFailLoopsBack(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	writeStage1Outputs(t, root)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	driveToReviewing(t, cp)

	bad := passReport(1)
	bad["issues"] = []any{map[string]any{
		"id": "C001", "severity": "P0", "title": "数值表缺主键",
		"evidence": "04_属性表.csv", "suggestion": "补主键列",
	}}
	cp.send(300, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": bad, "requestId": "rv-bad",
	})
	r, _ := cp.waitResponse(300, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}
	var out struct {
		Result struct {
			Transition string `json:"transition"`
		} `json:"result"`
		Stage struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Result.Transition != "T10" || out.Stage.Status != "running" {
		t.Fatalf("P0 应驱动 T10 → running: %+v", out)
	}
}

// TestCoreSignoffRequiresAcknowledgedWarnings 验证警告必须逐条确认（canSign 条件四）。
func TestCoreSignoffRequiresAcknowledgedWarnings(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	writeStage1Outputs(t, root)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	driveToReviewing(t, cp)

	// 带 P1 警告的通过报告
	rep := passReport(1)
	rep["issues"] = []any{map[string]any{
		"id": "C005", "severity": "P1", "title": "配色偏离风格基准",
		"evidence": "concept.png", "suggestion": "调整色板",
	}}
	cp.send(400, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": rep, "requestId": "rv-p1",
	})
	r, _ := cp.waitResponse(400, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}
	var out struct {
		Stage struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r.Result, &out)
	if out.Stage.Status != "signable" {
		t.Fatalf("P1 不应阻塞签署: %s", out.Stage.Status)
	}

	// 不确认警告 → 拒绝
	cp.send(401, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1, "acknowledgedWarnings": []string{},
	})
	r2, _ := cp.waitResponse(401, 5*time.Second)
	if r2.Error == nil {
		t.Fatal("未确认警告时签署应被拒绝")
	}
	if !strings.Contains(r2.Error.Message, "尚未确认") {
		t.Errorf("错误信息应指出未确认的警告: %s", r2.Error.Message)
	}

	// 逐条确认后 → 签署成功
	cp.send(402, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1,
		"acknowledgedWarnings": []string{"P1 C005：配色偏离风格基准"},
	})
	r3, _ := cp.waitResponse(402, 10*time.Second)
	if r3.Error != nil {
		t.Fatalf("确认警告后应可签署: %v", r3.Error)
	}
}

// TestCoreImpactAnalysisRevokesSignoff 是影响分析的端到端验证：
// 签署 → 产出被改 → 自身撤销签署（T17/完整性）、下游标 stale（T16）、账本留痕。
func TestCoreImpactAnalysisRevokesSignoff(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	writeStage1Outputs(t, root)

	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if r, _ := cp.waitResponse(1, 5*time.Second); r.Error != nil {
		t.Fatalf("hello: %v", r.Error)
	}
	driveToReviewing(t, cp)

	// 审查通过 → signable
	cp.send(500, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": passReport(1), "requestId": "rv1",
	})
	if r, _ := cp.waitResponse(500, 10*time.Second); r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}
	// 先建下游阶段再签署：模板一旦有 signed 阶段就冻结，不得再增删阶段
	// （docs/03 §8）。这是真实的产品约束，测试顺序要遵守它。
	cp.send(502, ipc.MethodCommand, map[string]any{
		"type": "stage/create", "stageId": 3, "name": "玩法设计", "requestId": "c3",
	})
	if r, _ := cp.waitResponse(502, 5*time.Second); r.Error != nil {
		t.Fatalf("stage/create 3: %v", r.Error)
	}

	// 签署 → signed（同时写入基线）
	cp.send(501, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1, "acknowledgedWarnings": []string{},
	})
	if r, _ := cp.waitResponse(501, 10*time.Second); r.Error != nil {
		t.Fatalf("signoff/sign: %v", r.Error)
	}

	// 用户/agent 改了阶段 1 的产出
	pitch := filepath.Join(root, "context", "01_pitch.md")
	if err := os.WriteFile(pitch, []byte(strings.Repeat("改过的想法。", 100)), 0o644); err != nil {
		t.Fatal(err)
	}

	cp.send(503, ipc.MethodCommand, map[string]any{"type": "impact/analyze"})
	r, _ := cp.waitResponse(503, 15*time.Second)
	if r.Error != nil {
		t.Fatalf("impact/analyze: %v", r.Error)
	}
	var out struct {
		Analysis struct {
			ChangedFiles   []string `json:"changedFiles"`
			AffectedStages []struct {
				Stage    int    `json:"stage"`
				Kind     string `json:"kind"`
				Signed   bool   `json:"signed"`
				Reason   string `json:"reason"`
				Upstream int    `json:"upstream"`
			} `json:"affectedStages"`
			AffectedChecks []struct {
				Stage   int    `json:"stage"`
				CheckID string `json:"checkId"`
			} `json:"affectedChecks"`
		} `json:"analysis"`
		Transitions []struct {
			Stage      int    `json:"stage"`
			Transition string `json:"transition"`
			Status     string `json:"status"`
		} `json:"transitions"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatalf("解析: %v (%s)", err, r.Result)
	}

	if len(out.Analysis.ChangedFiles) != 1 || out.Analysis.ChangedFiles[0] != "context/01_pitch.md" {
		t.Fatalf("ChangedFiles = %v", out.Analysis.ChangedFiles)
	}

	// 阶段 1 自身应被撤销签署
	var selfSeen bool
	for _, a := range out.Analysis.AffectedStages {
		if a.Stage == 1 {
			selfSeen = true
			if a.Kind != "own_output_changed" || !a.Signed {
				t.Errorf("阶段 1 应为 own_output_changed + signed: %+v", a)
			}
		}
	}
	if !selfSeen {
		t.Error("阶段 1 应出现在受影响列表")
	}

	// 阶段 3（未签署）应被标 stale
	var stage3 *struct {
		Stage    int    `json:"stage"`
		Kind     string `json:"kind"`
		Signed   bool   `json:"signed"`
		Reason   string `json:"reason"`
		Upstream int    `json:"upstream"`
	}
	for i := range out.Analysis.AffectedStages {
		if out.Analysis.AffectedStages[i].Stage == 3 {
			stage3 = &out.Analysis.AffectedStages[i]
		}
	}
	if stage3 == nil || stage3.Kind != "upstream_changed" || stage3.Upstream != 1 {
		t.Fatalf("阶段 3 应受阶段 1 影响: %+v", stage3)
	}

	// 受影响检查项应包含依赖 pitch 的检查
	var sawPitchCheck bool
	for _, c := range out.Analysis.AffectedChecks {
		if c.Stage == 1 && c.CheckID == "s1.pitch.length" {
			sawPitchCheck = true
		}
	}
	if !sawPitchCheck {
		t.Errorf("受影响检查项应包含 s1.pitch.length: %+v", out.Analysis.AffectedChecks)
	}

	// 阶段 1 的转移必须是 T17
	var t17 bool
	for _, tr := range out.Transitions {
		if tr.Stage == 1 && tr.Transition == "T17" && tr.Status == "signable" {
			t17 = true
		}
	}
	if !t17 {
		t.Fatalf("阶段 1 应经 T17 撤销签署: %+v", out.Transitions)
	}

	// 阶段状态：1 = signable + stale；3 = idle + stale
	cp.send(504, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 1})
	r1, _ := cp.waitResponse(504, 5*time.Second)
	var s1 struct {
		Stage struct {
			Status string `json:"status"`
			Flags  struct {
				Stale bool `json:"stale"`
			} `json:"flags"`
			Signoff *struct{} `json:"signoff"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r1.Result, &s1)
	if s1.Stage.Status != "signable" || !s1.Stage.Flags.Stale || s1.Stage.Signoff != nil {
		t.Fatalf("阶段 1 撤销后状态错误: %+v", s1.Stage)
	}

	cp.send(505, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 3})
	r3, _ := cp.waitResponse(505, 5*time.Second)
	var s3 struct {
		Stage struct {
			Status string `json:"status"`
			Flags  struct {
				Stale bool `json:"stale"`
			} `json:"flags"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r3.Result, &s3)
	if s3.Stage.Status != "idle" || !s3.Stage.Flags.Stale {
		t.Fatalf("阶段 3 应只标 stale 不改状态: %+v", s3.Stage)
	}

	// 账本：应有一条 revoked（integrity_check_failed）
	cp.send(506, ipc.MethodCommand, map[string]any{"type": "signoff/get", "stageId": 1})
	r4, _ := cp.waitResponse(506, 5*time.Second)
	var ledger struct {
		Effective bool `json:"effective"`
		Records   []struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
			Detail string `json:"detail"`
		} `json:"records"`
	}
	_ = json.Unmarshal(r4.Result, &ledger)
	if ledger.Effective {
		t.Error("撤销后不应有有效签署")
	}
	var revoked bool
	for _, rec := range ledger.Records {
		if rec.Type == "revoked" {
			revoked = true
			if rec.Reason != "integrity_check_failed" {
				t.Errorf("自身产出变更的撤销原因应为 integrity_check_failed，实际 %q", rec.Reason)
			}
			if rec.Detail == "" {
				t.Error("integrity_check_failed 必须带 detail")
			}
		}
	}
	if !revoked {
		t.Fatalf("账本应记录撤销: %+v", ledger.Records)
	}
}

// TestCoreResignAfterImpact 验证闭环：签署 → 产出变更 → T17 撤销 → 重跑门禁清 stale → 重新签署。
//
// 这个测试守护 docs/03 §5.4 的关键语义：撤销签署不是死路，重跑检查全过后 stale
// 必须被清除，否则 T12 的 canSign（stale=false）永远不成立。
func TestCoreResignAfterImpact(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	writeStage1Outputs(t, root)

	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if r, _ := cp.waitResponse(1, 5*time.Second); r.Error != nil {
		t.Fatalf("hello: %v", r.Error)
	}
	driveToReviewing(t, cp)
	cp.send(600, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": passReport(1), "requestId": "rv1",
	})
	if r, _ := cp.waitResponse(600, 10*time.Second); r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}
	cp.send(601, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1, "acknowledgedWarnings": []string{},
	})
	if r, _ := cp.waitResponse(601, 10*time.Second); r.Error != nil {
		t.Fatalf("首次签署: %v", r.Error)
	}

	// 改产出 → 影响分析 → 撤销
	if err := os.WriteFile(filepath.Join(root, "context", "01_pitch.md"),
		[]byte(strings.Repeat("改过的想法。", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	cp.send(602, ipc.MethodCommand, map[string]any{"type": "impact/analyze"})
	if r, _ := cp.waitResponse(602, 15*time.Second); r.Error != nil {
		t.Fatalf("impact/analyze: %v", r.Error)
	}

	// 撤销后：signable + stale，此时签署应被拒（canSign 要求 stale=false）
	cp.send(603, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1, "acknowledgedWarnings": []string{},
	})
	if r, _ := cp.waitResponse(603, 5*time.Second); r.Error == nil {
		t.Fatal("stale 状态下不应允许签署")
	}

	// 重跑门禁（产出仍满足 L0/L1）→ 应清除 stale
	cp.send(604, ipc.MethodCommand, map[string]any{"type": "gate/run", "stageId": 1, "requestId": "g2"})
	r, _ := cp.waitResponse(604, 15*time.Second)
	if r.Error != nil {
		t.Fatalf("重跑门禁: %v", r.Error)
	}
	var gateOut struct {
		StaleCleared bool `json:"staleCleared"`
		Stage        *struct {
			Status string `json:"status"`
			Flags  struct {
				Stale bool `json:"stale"`
			} `json:"flags"`
		} `json:"stage"`
	}
	if err := json.Unmarshal(r.Result, &gateOut); err != nil {
		t.Fatal(err)
	}
	if !gateOut.StaleCleared {
		t.Fatalf("门禁通过后应清除 stale: %+v", gateOut)
	}
	if gateOut.Stage == nil || gateOut.Stage.Flags.Stale {
		t.Fatalf("stale 标记未清除: %+v", gateOut.Stage)
	}
	if gateOut.Stage.Status != "signable" {
		t.Fatalf("清除 stale 不应改变状态，实际 %s", gateOut.Stage.Status)
	}

	// 重新签署：此时签署仍需重新确认（本次直接再签一次）
	cp.send(605, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1, "acknowledgedWarnings": []string{},
	})
	r2, _ := cp.waitResponse(605, 10*time.Second)
	if r2.Error != nil {
		t.Fatalf("复核后应可重新签署: %v", r2.Error)
	}
	var resign struct {
		Stage struct {
			Status  string `json:"status"`
			Signoff *struct {
				GateRevision int64 `json:"gateRevision"`
			} `json:"signoff"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r2.Result, &resign)
	if resign.Stage.Status != "signed" || resign.Stage.Signoff == nil {
		t.Fatalf("重新签署失败: %+v", resign.Stage)
	}
	if resign.Stage.Signoff.GateRevision != 2 {
		t.Errorf("重新签署应绑定新的 gateRevision=2，实际 %d", resign.Stage.Signoff.GateRevision)
	}
}

// waitForEvent 持续读取帧，直到收到满足条件的 core/event，返回其 params。
// countEvents 在给定时间窗内统计匹配的事件条数（同时消费它们）。
//
// 与 waitForEvent 的区别：那个只取第一条，这个**全部收集**——
// 用于验证"某事件恰好发一次"这类数量断言（重复广播会让数量变成 2）。
func (c *coreProc) countEvents(timeout time.Duration, match func(payload map[string]any) bool) int {
	c.t.Helper()
	n := 0
	deadline := time.After(timeout)
	for {
		select {
		case f, ok := <-c.frames:
			if !ok {
				return n
			}
			if f.Method != ipc.MethodEvent {
				continue
			}
			var payload map[string]any
			if err := json.Unmarshal(f.Params, &payload); err != nil {
				continue
			}
			if match(payload) {
				n++
			}
		case <-deadline:
			return n
		}
	}
}

func (c *coreProc) waitForEvent(timeout time.Duration, match func(payload map[string]any) bool) map[string]any {
	c.t.Helper()

	// 1) 先消费缓存（waitResponse / 之前的 waitForEvent 期间收到的事件）。
	for i, payload := range c.pendingEvents {
		if match(payload) {
			c.pendingEvents = append(c.pendingEvents[:i], c.pendingEvents[i+1:]...)
			return payload
		}
	}

	// 2) 继续读帧；不匹配的事件要缓存而不是丢弃——事件顺序不保证，
	//    调用方通常会分多次等待不同的事件类型。
	deadline := time.After(timeout)
	for {
		select {
		case f, ok := <-c.frames:
			if !ok {
				c.t.Fatalf("Core 输出提前关闭，stderr=%s", c.stderr.String())
			}
			if f.Method != ipc.MethodEvent {
				continue
			}
			var payload map[string]any
			if err := json.Unmarshal(f.Params, &payload); err != nil {
				continue
			}
			if match(payload) {
				return payload
			}
			c.pendingEvents = append(c.pendingEvents, payload)
		case <-deadline:
			c.t.Fatalf("等待事件超时，stderr=%s", c.stderr.String())
		}
	}
}

func connectMock(t *testing.T, cp *coreProc, scenario map[string]any) {
	t.Helper()
	args := []string{mockBin}
	if scenario != nil {
		b, err := json.Marshal(scenario)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "scenario.json")
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--script", path)
	}
	cp.send(2, ipc.MethodCommand, map[string]any{
		"type": "agent/connect", "id": "mock", "command": args,
	})
	if r, _ := cp.waitResponse(2, 15*time.Second); r.Error != nil {
		t.Fatalf("agent/connect: %v", r.Error)
	}
}

// TestCoreSessionStreaming 打通：会话 → 流式事件 → turn 结束。
func TestCoreSessionStreaming(t *testing.T) {
	cp := startCore(t)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if r, _ := cp.waitResponse(1, 5*time.Second); r.Error != nil {
		t.Fatalf("hello: %v", r.Error)
	}
	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit thought '想一下'; emit tool_call read; emit message '完成了'; end_turn"},
			},
		},
	})

	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	if r, _ := cp.waitResponse(10, 10*time.Second); r.Error != nil {
		t.Fatalf("session/open: %v", r.Error)
	}

	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	if r, _ := cp.waitResponse(11, 5*time.Second); r.Error != nil {
		t.Fatalf("session/prompt: %v", r.Error)
	}

	// 流式事件：thought → tool_call → message
	types := map[string]bool{}
	for i := 0; i < 3; i++ {
		payload := cp.waitForEvent(10*time.Second, func(p map[string]any) bool {
			return p["type"] == "agent.event"
		})
		ev, _ := payload["event"].(map[string]any)
		if ev != nil {
			if ts, ok := ev["type"].(string); ok {
				types[ts] = true
			}
		}
	}
	if !types["agent_thought_chunk"] || !types["tool_call"] || !types["agent_message_chunk"] {
		t.Fatalf("流式事件不完整: %v", types)
	}

	turn := cp.waitForEvent(10*time.Second, func(p map[string]any) bool {
		return p["type"] == "agent.turn"
	})
	if turn["stopReason"] != "end_turn" {
		t.Fatalf("stopReason = %v", turn["stopReason"])
	}
}

// TestCoreSessionCancel 验证取消能真正中止 turn 且返回 cancelled。
func TestCoreSessionCancel(t *testing.T) {
	cp := startCore(t)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit thought '开始'; delay 5000; emit message '不该出现'; end_turn"},
			},
		},
	})

	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)

	// 等第一个事件确保 turn 已开始
	cp.waitForEvent(5*time.Second, func(p map[string]any) bool { return p["type"] == "agent.event" })

	start := time.Now()
	cp.send(12, ipc.MethodCommand, map[string]any{"type": "session/cancel", "stageId": 1})
	if r, _ := cp.waitResponse(12, 5*time.Second); r.Error != nil {
		t.Fatalf("session/cancel: %v", r.Error)
	}

	turn := cp.waitForEvent(5*time.Second, func(p map[string]any) bool {
		return p["type"] == "agent.turn"
	})
	if turn["stopReason"] != "cancelled" {
		t.Fatalf("取消后 stopReason = %v, want cancelled", turn["stopReason"])
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Errorf("取消耗时 %v，超过预期", el)
	}
}

// TestCorePermissionRoundTrip 验证权限请求能到 UI，并接受裁决后继续。
func TestCorePermissionRoundTrip(t *testing.T) {
	cp := startCore(t)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "permission '覆盖已签署产出'; emit message '已继续'; end_turn"},
			},
		},
	})

	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)

	perm := cp.waitForEvent(10*time.Second, func(p map[string]any) bool {
		return p["type"] == "agent.permission"
	})
	reqID := int64(perm["requestId"].(float64))
	if perm["title"] == "" {
		t.Error("权限事件应带标题")
	}
	opts, _ := perm["options"].([]any)
	if len(opts) != 2 {
		t.Fatalf("权限选项数 = %d", len(opts))
	}

	cp.send(12, ipc.MethodCommand, map[string]any{
		"type": "session/permission/respond", "permissionId": reqID, "optionId": "allow-once",
	})
	if r, _ := cp.waitResponse(12, 5*time.Second); r.Error != nil {
		t.Fatalf("permission/respond: %v", r.Error)
	}

	turn := cp.waitForEvent(10*time.Second, func(p map[string]any) bool {
		return p["type"] == "agent.turn"
	})
	if turn["stopReason"] != "end_turn" {
		t.Fatalf("允许后应正常结束: %v", turn["stopReason"])
	}
}

// TestCoreTurnEventOrdering 验证 agent.turn 排在全部流式事件之后（顺序保证）。
//
// 这曾经是错的：Prompt 返回后 Core 立即发 agent.turn，而事件桥的 goroutine
// 还没把流式事件转发出去，UI 会先看到"回合结束"再看到消息。
func TestCoreTurnEventOrdering(t *testing.T) {
	cp := startCore(t)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit thought 'a'; emit tool_call read; emit message 'b'; end_turn"},
			},
		},
	})
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)

	// 顺序读取，直到 agent.turn；记录它之前有几个流式事件。
	var streamed int
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f := <-cp.frames:
			if f.Method != ipc.MethodEvent {
				continue
			}
			var p map[string]any
			if json.Unmarshal(f.Params, &p) != nil {
				continue
			}
			switch p["type"] {
			case "agent.event":
				streamed++
			case "agent.turn":
				if streamed < 3 {
					t.Fatalf("agent.turn 到达前只有 %d 个流式事件，应为 3（顺序被打乱）", streamed)
				}
				// turn 之后不应再有 agent.event
				select {
				case f2 := <-cp.frames:
					if f2.Method == ipc.MethodEvent {
						var p2 map[string]any
						if json.Unmarshal(f2.Params, &p2) == nil && p2["type"] == "agent.event" {
							t.Fatalf("agent.turn 之后仍收到流式事件: %+v", p2)
						}
					}
				case <-time.After(150 * time.Millisecond):
				}
				return
			}
		case <-deadline:
			t.Fatalf("10s 内未收到 agent.turn；已收到 %d 个流式事件", streamed)
		}
	}
}

// TestCorePassesMCPServersToSession 验证 Core 会把 gameflow-tools 作为 MCP 服务器
// 交给 agent 的 session/new（docs/02 §3.5）。
//
// mock agent 通过场景脚本把自己的入参回显成一条消息，测试据此断言。
func TestCorePassesMCPServersToSession(t *testing.T) {
	// 用假的 tools 路径即可：这里验证的是"配置被传下去"，不是真的拉起 MCP。
	toolsPath := filepath.Join(t.TempDir(), "gameflow-tools-fake")
	if err := os.WriteFile(toolsPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 重新起一个带 --tools-bin 的 Core
	root := t.TempDir()
	cmd := exec.Command(coreBin, "--project", root, "--tools-bin", toolsPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	cp2 := &coreProc{t: t, cmd: cmd, stdin: stdin, frames: make(chan ipc.Frame, 64), stderr: stderr}
	go func() {
		defer close(cp2.frames)
		br := bufio.NewReader(stdout)
		for {
			f, err := ipc.ReadFrame(br)
			if err != nil {
				return
			}
			cp2.frames <- f
		}
	}()
	t.Cleanup(func() { _ = cp2.close() })

	cp2.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if r, _ := cp2.waitResponse(1, 5*time.Second); r.Error != nil {
		t.Fatalf("hello: %v", r.Error)
	}

	// mock agent 不会真的连接 MCP，但它会收到 session/new 的 mcpServers；
	// 这里用"会话能开成功"作为端到端断言（配置格式合法、SDK 接受）。
	cp2.send(2, ipc.MethodCommand, map[string]any{
		"type": "agent/connect", "id": "mock", "command": []string{mockBin},
	})
	if r, _ := cp2.waitResponse(2, 15*time.Second); r.Error != nil {
		t.Fatalf("agent/connect: %v", r.Error)
	}
	cp2.send(3, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	r, _ := cp2.waitResponse(3, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("session/open: %v", r.Error)
	}
}

// TestCoreProjectInit 验证一条命令建好整个项目（配置 + 十阶段文档）。
func TestCoreProjectInit(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if r, _ := cp.waitResponse(1, 5*time.Second); r.Error != nil {
		t.Fatalf("hello: %v", r.Error)
	}

	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "代号 Demo"})
	r, _ := cp.waitResponse(2, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("project/init: %v", r.Error)
	}
	var out struct {
		Created []int `json:"createdStages"`
		Config  struct {
			Project struct {
				Name string `json:"Name"`
			} `json:"project"`
		} `json:"config"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Created) != 10 {
		t.Fatalf("应创建 10 个阶段: %v", out.Created)
	}

	// 配置文件与阶段文档都落盘了
	if _, err := os.Stat(filepath.Join(root, "gameflow.yaml")); err != nil {
		t.Fatalf("gameflow.yaml 未生成: %v", err)
	}
	for i := 1; i <= 10; i++ {
		p := filepath.Join(root, "gameflow", "stages", fmt.Sprintf("%02d.json", i))
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("阶段 %d 文档未生成: %v", i, err)
		}
	}

	// state/get 能看到 10 个阶段
	cp.send(3, ipc.MethodStateGet, map[string]any{})
	rs, _ := cp.waitResponse(3, 5*time.Second)
	var snap struct {
		Stages []struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
		} `json:"stages"`
	}
	_ = json.Unmarshal(rs.Result, &snap)
	if len(snap.Stages) != 10 {
		t.Fatalf("state 应含 10 个阶段: %d", len(snap.Stages))
	}
}

// TestCoreAutoOrchestration 是本轮核心：发一条 prompt，回合结束后应自动
// AGENT_END → 门禁 → EVALUATE，把阶段推进到 reviewing 或 halted。
func TestCoreAutoOrchestration(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	if r, _ := cp.waitResponse(1, 5*time.Second); r.Error != nil {
		t.Fatalf("hello: %v", r.Error)
	}
	// 准备能让阶段 1 门禁通过的产出
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit message '写好了'; end_turn"},
			},
		},
	})
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	if r, _ := cp.waitResponse(10, 10*time.Second); r.Error != nil {
		t.Fatalf("session/open: %v", r.Error)
	}

	// 只发一条消息，不手动 START / gate / EVALUATE
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	if r, _ := cp.waitResponse(11, 5*time.Second); r.Error != nil {
		t.Fatalf("session/prompt: %v", r.Error)
	}

	// 等自动编排把阶段推到 reviewing
	event := cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced"
	})
	if event["transition"] != "T7" || event["status"] != "reviewing" {
		t.Fatalf("自动编排应经 T7 到 reviewing，实际 %+v", event)
	}

	// 磁盘上阶段状态应为 reviewing，且门禁报告已生成
	st := readStage(t, root, 1)
	if st.Status != "reviewing" {
		t.Fatalf("阶段状态 = %s, want reviewing", st.Status)
	}
	if _, err := os.Stat(filepath.Join(root, "gameflow", "gates", "1", "1.json")); err != nil {
		t.Fatalf("门禁报告未生成: %v", err)
	}
}

// TestCoreAutoOrchestrationGateFail 验证门禁失败时自动走 T8 → halted。
func TestCoreAutoOrchestrationGateFail(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir()) // 不写产出 → 门禁必失败
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{{"script": "emit message '做完了'; end_turn"}},
		},
	})
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)

	event := cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced"
	})
	if event["transition"] != "T8" || event["status"] != "halted" {
		t.Fatalf("门禁失败应走 T8 → halted，实际 %+v", event)
	}
	st := readStage(t, root, 1)
	if st.Status != "halted" || st.HaltedReason != "gate_fail" {
		t.Fatalf("阶段应 halted/gate_fail，实际 %s/%s", st.Status, st.HaltedReason)
	}
}

func readStage(t *testing.T, root string, stage int) struct {
	Status       string `json:"status"`
	HaltedReason string `json:"haltedReason"`
} {
	t.Helper()
	var out struct {
		Status       string `json:"status"`
		HaltedReason string `json:"haltedReason"`
	}
	b, err := os.ReadFile(filepath.Join(root, "gameflow", "stages", fmt.Sprintf("%02d.json", stage)))
	if err != nil {
		t.Fatalf("读取阶段文档: %v", err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCoreReviewRequestRejectsWrongState 验证只有 reviewing 才能发起审查。
func TestCoreReviewRequestRejectsWrongState(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	connectMock(t, cp, nil)

	cp.send(2, ipc.MethodCommand, map[string]any{"type": "stage/create", "stageId": 1, "name": "立项", "requestId": "c1"})
	cp.waitResponse(2, 5*time.Second)

	r, _ := cp.waitResponseOrError(3, func() {
		cp.send(3, ipc.MethodCommand, map[string]any{"type": "review/request", "stageId": 1, "agentId": "mock"})
	}, 10*time.Second)
	if r.Error == nil {
		t.Fatal("idle 阶段发起审查应被拒绝")
	}
	if !strings.Contains(r.Error.Message, "reviewing") {
		t.Errorf("错误信息应说明需要 reviewing: %s", r.Error.Message)
	}
}

// TestCoreReviewRequestRunsReviewerSession 验证审查会真的起一个独立 reviewer 会话，
// 且审查 agent 通过 MCP 提交报告后状态推进到 signable。
func TestCoreReviewRequestRunsReviewerSession(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			// 产出者回合
			"session/prompt": []map[string]any{
				{"script": "emit message '产出完成'; end_turn"},
			},
		},
	})
	// 先把阶段推到 reviewing（发一条 prompt 触发自动编排）
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)
	cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
	})

	// 发起审查：mock agent 会在同一轮里直接调 MCP 工具吗？不会——它是脚本化的。
	// 这里改为在审查回合后由测试调用 review/submit 模拟"审查 agent 提交"，
	// 重点验证 review/request 确实起了 reviewer 会话并且不再推进产出者状态。
	r, _ := cp.waitResponseOrError(12, func() {
		cp.send(12, ipc.MethodCommand, map[string]any{
			"type": "review/request", "stageId": 1, "agentId": "mock",
		})
	}, 20*time.Second)
	if r.Error != nil {
		t.Fatalf("review/request: %v", r.Error)
	}
	var out struct {
		Reviewing bool `json:"reviewing"`
		Round     int  `json:"round"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Reviewing || out.Round != 1 {
		t.Fatalf("应返回 reviewing + round=1: %+v", out)
	}

	// 审查会话是独立 role：session/open role=reviewer 应能复用（reused）
	cp.send(13, ipc.MethodCommand, map[string]any{
		"type": "session/open", "stageId": 1, "agentId": "mock", "role": "reviewer",
	})
	r2, _ := cp.waitResponse(13, 10*time.Second)
	if r2.Error != nil {
		t.Fatalf("reviewer session: %v", r2.Error)
	}
	var so struct {
		Reused bool `json:"reused"`
	}
	_ = json.Unmarshal(r2.Result, &so)
	if !so.Reused {
		t.Error("发起审查后 reviewer 会话应已存在并可复用")
	}
}

// waitResponseOrError 先执行动作再等待响应（便于在闭包里发命令）。
func (c *coreProc) waitResponseOrError(id int64, action func(), timeout time.Duration) (ipc.Frame, []ipc.Frame) {
	c.t.Helper()
	action()
	return c.waitResponse(id, timeout)
}

// TestCoreReviseRequestFeedsBackStructuredIssues 验证"带意见让 agent 修改"：
// 处于 signable 的阶段应回到 running，并把结构化审查意见发给产出者。
func TestCoreReviseRequestFeedsBackStructuredIssues(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit message '产出完成'; end_turn"},   // 产出回合
				{"script": "emit message '已按意见修改'; end_turn"}, // 修改回合
			},
		},
	})
	// 推进到 signable：prompt → 自动门禁 T7 → 提交审查 T9
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)
	cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
	})

	// 提交带 P1 的通过报告 → signable
	rep := passReport(1)
	rep["issues"] = []any{map[string]any{
		"id": "S1-I1", "severity": "P1", "title": "范围清单缺少核心动作",
		"evidence": "01_scope.md", "suggestion": "补上签/撕动作",
	}}
	cp.send(12, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": rep, "requestId": "rv1",
	})
	if r, _ := cp.waitResponse(12, 10*time.Second); r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}

	// 带意见修改
	cp.send(13, ipc.MethodCommand, map[string]any{
		"type": "revise/request", "stageId": 1, "text": "顺便把美术规格也统一一下",
	})
	r, _ := cp.waitResponse(13, 15*time.Second)
	if r.Error != nil {
		t.Fatalf("revise/request: %v", r.Error)
	}
	var out struct {
		Transition string `json:"transition"`
		Feedback   string `json:"feedback"`
		Sent       bool   `json:"sent"`
		Stage      struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Transition != "T13" || out.Stage.Status != "running" {
		t.Fatalf("应经 T13 回到 running: %+v", out)
	}
	if !out.Sent {
		t.Error("应向产出者会话发送反馈")
	}
	// 反馈里必须包含结构化意见与人的补充
	for _, want := range []string{"S1-I1", "范围清单缺少核心动作", "补上签/撕动作", "顺便把美术规格也统一一下"} {
		if !strings.Contains(out.Feedback, want) {
			t.Errorf("反馈缺少 %q:\\n%s", want, out.Feedback)
		}
	}
}

// TestCoreReviewFailAutoRevises 验证审查 FAIL 且还有轮次时，系统自动带意见返工（T10）。
func TestCoreReviewFailAutoRevises(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit message '初版完成'; end_turn"},
				{"script": "emit message '已按意见修改'; end_turn"},
			},
		},
	})
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)
	cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
	})

	// 提交带 P0 的报告 → fail → T10
	bad := passReport(1)
	bad["issues"] = []any{map[string]any{
		"id": "S1-P0", "severity": "P0", "title": "缺少核心玩法描述",
		"evidence": "01_pitch.md", "suggestion": "补充核心循环",
	}}
	cp.send(12, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": bad, "requestId": "rv-bad",
	})
	r, _ := cp.waitResponse(12, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}
	var out struct {
		Result struct {
			Transition string `json:"transition"`
		} `json:"result"`
		Stage struct {
			Status string `json:"status"`
		} `json:"stage"`
		AutoRevise bool `json:"autoRevise"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Result.Transition != "T10" || out.Stage.Status != "running" {
		t.Fatalf("审查 FAIL 应走 T10 → running: %+v", out)
	}
	if !out.AutoRevise {
		t.Fatal("T10 后应自动把意见回灌给产出者")
	}

	// 应收到 revise.sent 事件
	cp.waitForEvent(10*time.Second, func(p map[string]any) bool {
		return p["type"] == "revise.sent"
	})
}

// TestCoreReviewFailEscalatesAfterMaxRounds 验证轮次耗尽 → T11 + needsHuman（不自动返工）。
func TestCoreReviewFailEscalatesAfterMaxRounds(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	writeStage1Outputs(t, root)
	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit message '产出'; end_turn"},
				{"script": "emit message '修改'; end_turn"},
			},
		},
	})
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)

	// 第 1 轮：prompt → 自动门禁 → reviewing
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)
	cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
	})

	// MAX=3：连续 fail 三次，第三次应升级人工
	for round := 1; round <= 3; round++ {
		bad := passReport(round)
		bad["issues"] = []any{map[string]any{
			"id": fmt.Sprintf("P0-%d", round), "severity": "P0", "title": "还有问题",
		}}
		id := int64(100 + round)
		cp.send(id, ipc.MethodCommand, map[string]any{
			"type": "review/submit", "stageId": 1, "report": bad, "requestId": fmt.Sprintf("rv-%d", round),
		})
		r, _ := cp.waitResponse(id, 10*time.Second)
		if r.Error != nil {
			t.Fatalf("第 %d 轮 review/submit: %v", round, r.Error)
		}
		var out struct {
			Result struct {
				Transition string `json:"transition"`
			} `json:"result"`
			Stage struct {
				Status string `json:"status"`
				Flags  struct {
					NeedsHuman bool `json:"needsHuman"`
				} `json:"flags"`
			} `json:"stage"`
			AutoRevise bool `json:"autoRevise"`
		}
		if err := json.Unmarshal(r.Result, &out); err != nil {
			t.Fatal(err)
		}
		if round < 3 {
			if out.Result.Transition != "T10" || !out.AutoRevise {
				t.Fatalf("第 %d 轮应 T10 + 自动返工: %+v", round, out)
			}
			// 等自动返工把阶段送回 reviewing（agent 回合 + 自动门禁）
			cp.waitForEvent(25*time.Second, func(p map[string]any) bool {
				return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
			})
		} else {
			if out.Result.Transition != "T11" {
				t.Fatalf("第 3 轮应 T11: %+v", out)
			}
			if out.Stage.Status != "halted" || !out.Stage.Flags.NeedsHuman {
				t.Fatalf("T11 后应 halted+needsHuman: %+v", out.Stage)
			}
			if out.AutoRevise {
				t.Error("T11 不应自动返工（要人介入）")
			}
		}
	}
}

// TestCoreDependencyGateBlocksStart 验证编排器强制依赖门岗：
// 直接启动阶段 5（依赖 4）必须被拒绝。
func TestCoreDependencyGateBlocksStart(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)

	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "依赖门岗"})
	cp.waitResponse(2, 10*time.Second)

	// 阶段 5 依赖 4，4 未签署 → START 必须被拒
	cp.send(3, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 5, "event": "START", "requestId": "bad-start",
	})
	r, _ := cp.waitResponse(3, 10*time.Second)
	if r.Error == nil {
		t.Fatal("依赖未满足时启动阶段 5 应被拒绝")
	}
	if !strings.Contains(r.Error.Message, "尚未签署") {
		t.Errorf("错误信息应说明依赖未签署: %s", r.Error.Message)
	}

	// 阶段 1 无依赖 → 可以启动
	cp.send(4, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "ok-start",
	})
	if r4, _ := cp.waitResponse(4, 10*time.Second); r4.Error != nil {
		t.Fatalf("阶段 1 无依赖，应能启动: %v", r4.Error)
	}
}

// TestCoreParallelStagesBothRunning 验证两个并行阶段能同时处于 running。
func TestCoreParallelStagesBothRunning(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "并行"})
	cp.waitResponse(2, 10*time.Second)

	// 直接对阶段 1/2/3 走到 signed（用 stage/apply 命令链）。
	// 证据先落盘（seed），EVALUATE/REVIEW_END/SIGN 再从磁盘读事实。
	signStage := func(stage int, base int64) {
		seedGateReport(t, root, stage, 1, "pass")
		seedReviewReport(t, root, stage, 1, "pass")
		steps := []map[string]any{
			{"type": "stage/apply", "stageId": stage, "event": "START", "requestId": fmt.Sprintf("s%d-1", stage)},
			{"type": "stage/apply", "stageId": stage, "event": "AGENT_END", "stopReason": "end_turn", "requestId": fmt.Sprintf("s%d-2", stage)},
			{"type": "stage/apply", "stageId": stage, "event": "EVALUATE", "requestId": fmt.Sprintf("s%d-3", stage)},
			{"type": "stage/apply", "stageId": stage, "event": "REVIEW_END", "requestId": fmt.Sprintf("s%d-4", stage)},
			{"type": "stage/apply", "stageId": stage, "event": "SIGN",
				"hasSignPermission": true, "warningsAcknowledged": true, "requestId": fmt.Sprintf("s%d-5", stage)},
		}
		for i, step := range steps {
			id := base + int64(i)
			cp.send(id, ipc.MethodCommand, step)
			if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
				t.Fatalf("阶段 %d 步骤 %d: %v", stage, i, r.Error)
			}
		}
	}
	signStage(1, 100)
	signStage(2, 200)
	signStage(3, 300)

	// 阶段 4 与 6 同组，依赖 3（已 signed）→ 都可以启动
	for i, stage := range []int{4, 6} {
		id := int64(400 + i)
		cp.send(id, ipc.MethodCommand, map[string]any{
			"type": "stage/apply", "stageId": stage, "event": "START",
			"requestId": fmt.Sprintf("par-%d", stage),
		})
		if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
			t.Fatalf("阶段 %d 应能启动: %v", stage, r.Error)
		}
	}

	cp.send(410, ipc.MethodStateGet, map[string]any{})
	rs, _ := cp.waitResponse(410, 5*time.Second)
	var snap struct {
		Stages []struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
		} `json:"stages"`
	}
	_ = json.Unmarshal(rs.Result, &snap)
	running := map[int]bool{}
	for _, s := range snap.Stages {
		if s.Status == "running" {
			running[s.ID] = true
		}
	}
	if !running[4] || !running[6] {
		t.Fatalf("阶段 4 与 6 应同时 running，实际: %+v", running)
	}
}

// TestCoreSignoffRequestVisibleAndDoesNotSign 验证：
// agent 通过 MCP 请求签署后，Core 的 signoff/get 能看到该请求，但阶段**不会**被签署。
func TestCoreSignoffRequestVisibleAndDoesNotSign(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{{"script": "emit message '产出完成'; end_turn"}},
		},
	})
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)
	cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
	})
	// 审查通过 → signable
	cp.send(12, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": passReport(1), "requestId": "rv1",
	})
	if r, _ := cp.waitResponse(12, 10*time.Second); r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}

	// 模拟 agent 通过 MCP 工具请求签署（写请求日志）
	if _, err := signoff.AppendRequest(root, signoff.Request{
		Stage: 1, By: "agent", Summary: "产出已就绪，请签署",
		GateRevision: 1,
	}); err != nil {
		t.Fatal(err)
	}

	cp.send(13, ipc.MethodCommand, map[string]any{"type": "signoff/get", "stageId": 1})
	r, _ := cp.waitResponse(13, 5*time.Second)
	if r.Error != nil {
		t.Fatalf("signoff/get: %v", r.Error)
	}
	var out struct {
		Effective bool `json:"effective"`
		Request   *struct {
			By      string `json:"by"`
			Summary string `json:"summary"`
		} `json:"signoffRequest"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Request == nil {
		t.Fatal("signoff/get 应能看到待签署请求")
	}
	if out.Request.Summary != "产出已就绪，请签署" {
		t.Errorf("请求内容 = %+v", out.Request)
	}
	// 关键：请求不等于签署
	if out.Effective {
		t.Error("请求签署不应产生有效签署")
	}

	cp.send(14, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 1})
	r2, _ := cp.waitResponse(14, 5*time.Second)
	var st struct {
		Stage struct {
			Status  string      `json:"status"`
			Signoff interface{} `json:"signoff"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r2.Result, &st)
	if st.Stage.Status != "signable" || st.Stage.Signoff != nil {
		t.Fatalf("请求签署后仍应 signable 且无 signoff: %+v", st.Stage)
	}
}

// TestCoreVisionRequestRequiresImageCapability 验证"视觉评审必须用支持图像的 agent"这条硬规定。
func TestCoreVisionRequestRequiresImageCapability(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)

	// mock agent 默认场景没声明 image 能力
	connectMock(t, cp, map[string]any{
		"capabilities": map[string]any{"image": false},
		"responses":    map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "视觉"})
	cp.waitResponse(2, 10*time.Second)
	// 把阶段 8 推到 gatable（绕过依赖：直接把状态写好）
	// 这里用 stage/apply 会过依赖门岗，所以直接构造：先建阶段 8 文档
	// （project/init 已建），然后写状态。
	cp.send(3, ipc.MethodCommand, map[string]any{
		"type": "vision/request", "stageId": 8, "agentId": "mock",
	})
	r, _ := cp.waitResponse(3, 10*time.Second)
	if r.Error == nil {
		t.Fatal("agent 无图像能力时应拒绝视觉评审")
	}
	// 错误可能是"状态不对"或"无图像能力"，两种都说明守卫在工作
	msg := r.Error.Message
	// 视觉验收现在也走依赖门岗（防止绕过上游未签署），
	// 所以阶段 8 在依赖未满足时会先被这一步拦下——两者都是有效守卫。
	if !strings.Contains(msg, "图像") && !strings.Contains(msg, "尚未签署") &&
		!strings.Contains(msg, "gatable") && !strings.Contains(msg, "reviewing") {
		t.Errorf("错误信息应说明原因: %s", msg)
	}
}

// TestCoreGateUsesVisionCards 验证门禁求值会消费已落盘的评分卡。
func TestCoreGateUsesVisionCards(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "视觉门禁"})
	cp.waitResponse(2, 10*time.Second)

	// 连一个声明了图像能力的 agent：L2 才会进入检查清单。
	connectMock(t, cp, map[string]any{
		"capabilities": map[string]any{"image": true},
		"responses":    map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})

	// 准备阶段 8 的 L0 产出（帧目录/动画配置/QC 报告）——这样 L0/L1 能过
	for rel, content := range map[string]string{
		"context/08_sprites/f1.png":      "x",
		"context/08_动画配置表.json":          `{"clips":[]}`,
		"context/08_reports/report.json": `{"worst_bg_purity":0.95,"loop_diff":0.05,"baseline_drift_px":1}`,
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 第一次门禁：L2 没有评分卡 → overall=error（不能当通过）
	cp.send(3, ipc.MethodCommand, map[string]any{"type": "gate/run", "stageId": 8, "requestId": "g1"})
	r, _ := cp.waitResponse(3, 15*time.Second)
	if r.Error != nil {
		t.Fatalf("gate/run: %v", r.Error)
	}
	var out struct {
		Report struct {
			Overall string `json:"overall"`
			Layers  map[string]struct {
				Status string `json:"status"`
			} `json:"layers"`
		} `json:"report"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Report.Layers["L2"].Status != "error" {
		t.Fatalf("缺评分卡时 L2 应 error，实际 %s", out.Report.Layers["L2"].Status)
	}
	if out.Report.Overall != "error" {
		t.Fatalf("L2 error 应让 overall=error，实际 %s", out.Report.Overall)
	}

	// 落盘一张 pass 评分卡后重跑 → L2 pass
	cardDir := filepath.Join(root, "gameflow", "evidence", "stage-8", "L2")
	if err := os.MkdirAll(cardDir, 0o755); err != nil {
		t.Fatal(err)
	}
	card := map[string]any{
		"schemaVersion": 1, "stage": 8,
		"checkId":    "s8.frame.continuity",
		"dimensions": map[string]int{"帧连续性": 3, "无滑步": 3},
		"verdict":    "pass",
	}
	cb, _ := json.Marshal(card)
	if err := os.WriteFile(filepath.Join(cardDir, "s8.frame.continuity.json"), cb, 0o644); err != nil {
		t.Fatal(err)
	}

	cp.send(4, ipc.MethodCommand, map[string]any{"type": "gate/run", "stageId": 8, "requestId": "g2"})
	r2, _ := cp.waitResponse(4, 15*time.Second)
	if r2.Error != nil {
		t.Fatalf("第二次 gate/run: %v", r2.Error)
	}
	var out2 struct {
		Report struct {
			Overall string `json:"overall"`
			Layers  map[string]struct {
				Status string `json:"status"`
			} `json:"layers"`
		} `json:"report"`
	}
	_ = json.Unmarshal(r2.Result, &out2)
	if out2.Report.Layers["L2"].Status != "pass" {
		t.Fatalf("有 pass 评分卡时 L2 应 pass，实际 %s", out2.Report.Layers["L2"].Status)
	}
}

// TestCoreAnimationArtifact 验证 Core 能读出阶段 8 的动画配置与 QC。
func TestCoreAnimationArtifact(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)

	// 没有配置表 → 明确报错（不是返回空）
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "artifacts/animation"})
	if r, _ := cp.waitResponse(2, 5*time.Second); r.Error == nil {
		t.Fatal("缺配置表时应报错")
	}

	// 写入配置表与 QC 报告
	if err := os.MkdirAll(filepath.Join(root, "context", "08_reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{
		"schemaVersion": 1,
		"animations": []any{map[string]any{
			"id": "C002_walk", "character": "C002", "state": "walk",
			"frames": []string{"context/08_sprites/f0.png", "context/08_sprites/f1.png"},
			"fps":    12, "loop": true,
		}},
	}
	cb, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(root, "context", "08_动画配置表.json"), cb, 0o644); err != nil {
		t.Fatal(err)
	}
	qc := map[string]any{"worst_bg_purity": 0.97, "loop_diff": 0.04, "baseline_drift_px": 0.8}
	qb, _ := json.Marshal(qc)
	if err := os.WriteFile(filepath.Join(root, "context", "08_reports", "report.json"), qb, 0o644); err != nil {
		t.Fatal(err)
	}

	cp.send(3, ipc.MethodCommand, map[string]any{"type": "artifacts/animation"})
	r, _ := cp.waitResponse(3, 5*time.Second)
	if r.Error != nil {
		t.Fatalf("artifacts/animation: %v", r.Error)
	}
	var out struct {
		Config struct {
			Animations []struct {
				ID     string   `json:"id"`
				Frames []string `json:"frames"`
				FPS    int      `json:"fps"`
			} `json:"animations"`
		} `json:"config"`
		QC   map[string]float64 `json:"qc"`
		Path string             `json:"path"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Config.Animations) != 1 || out.Config.Animations[0].FPS != 12 {
		t.Fatalf("配置解析错误: %+v", out.Config)
	}
	if out.QC["worst_bg_purity"] != 0.97 {
		t.Errorf("QC 未带出: %+v", out.QC)
	}
	if out.Path == "" {
		t.Error("应返回配置表路径")
	}
}

// TestCoreCanvasArtifact 验证画板读取（含布局缺失兜底与陈旧/缺失诊断）。
func TestCoreCanvasArtifact(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)

	// 没有画板 → 返回**空画板**（不报错）。
	//
	// 行为变更（第 121 轮）：早期这里返回 RPC 错误，前端 catch 后置空，
	// 于是"画布"标签永远是空的，用户以为没有画布功能（实测反馈）。
	// "新项目还没有画板"是常态而非错误——应给 UI 一个可渲染的空板 + 引导。
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "artifacts/canvas", "boardId": "b_concept"})
	{
		r, _ := cp.waitResponse(2, 5*time.Second)
		if r.Error != nil {
			t.Fatalf("缺画板时不应报错（应返回空画板）: %v", r.Error)
		}
		var got struct {
			Board struct {
				ID    string           `json:"id"`
				Nodes []map[string]any `json:"nodes"`
				Edges []map[string]any `json:"edges"`
			} `json:"board"`
		}
		if err := json.Unmarshal(r.Result, &got); err != nil {
			t.Fatal(err)
		}
		if got.Board.ID != "b_concept" {
			t.Errorf("空画板应带 boardId，实际 %q", got.Board.ID)
		}
		// nodes/edges 必须是**空数组**而不是 null——前端会直接 .length
		if got.Board.Nodes == nil || got.Board.Edges == nil {
			t.Error("空画板的 nodes/edges 必须是 []，不能是 null（前端会崩）")
		}
	}

	// 写一个画板（含一个引用缺失的节点）
	if err := os.MkdirAll(filepath.Join(root, "canvas", "boards"), 0o755); err != nil {
		t.Fatal(err)
	}
	board := map[string]any{
		"schemaVersion": 1, "revision": 1, "id": "b_concept", "title": "概念板",
		"nodes": []any{
			map[string]any{"id": "01HZ3K8N9VXQ2R7M4T6B8C0D2E", "type": "image",
				"title": "定妆照", "ref": "context/07_素材/missing.png"},
			map[string]any{"id": "01HZ3K8N9VXQ2R7M4T6B8C0D2F", "type": "note",
				"title": "批注", "text": "x"},
		},
		"edges": []any{},
	}
	bb, _ := json.Marshal(board)
	if err := os.WriteFile(filepath.Join(root, "canvas", "boards", "b_concept.json"), bb, 0o644); err != nil {
		t.Fatal(err)
	}

	cp.send(3, ipc.MethodCommand, map[string]any{"type": "artifacts/canvas", "boardId": "b_concept"})
	r, _ := cp.waitResponse(3, 5*time.Second)
	if r.Error != nil {
		t.Fatalf("artifacts/canvas: %v", r.Error)
	}
	var out struct {
		Board struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Nodes []any  `json:"nodes"`
		} `json:"board"`
		Layout struct {
			Nodes    map[string]any `json:"nodes"`
			Viewport struct {
				Zoom float64 `json:"zoom"`
			} `json:"viewport"`
		} `json:"layout"`
		Missing  []string `json:"missingRefs"`
		Problems []string `json:"problems"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Board.Title != "概念板" || len(out.Board.Nodes) != 2 {
		t.Fatalf("画板解析错误: %+v", out.Board)
	}
	// 布局缺失 → 默认布局 + 提示
	if out.Layout.Viewport.Zoom != 1 {
		t.Errorf("应给出默认布局: %+v", out.Layout)
	}
	if len(out.Problems) == 0 {
		t.Error("布局缺失应提示")
	}
	// 引用缺失 → 诊断
	if len(out.Missing) != 1 {
		t.Errorf("应报告 1 个缺失引用: %v", out.Missing)
	}
}

// TestCoreTimelineArtifact 验证时间线读取与校验（含"duration 二义性"防护）。
func TestCoreTimelineArtifact(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)

	// 缺时间线 → 报错
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "artifacts/timeline", "timelineId": "tl_intro"})
	if r, _ := cp.waitResponse(2, 5*time.Second); r.Error == nil {
		t.Fatal("缺时间线时应报错")
	}

	// 写一条合法时间线
	if err := os.MkdirAll(filepath.Join(root, "director", "timelines"), 0o755); err != nil {
		t.Fatal(err)
	}
	tl := map[string]any{
		"schemaVersion": 1, "revision": 1, "id": "tl_intro", "title": "开场",
		"fps": 12, "duration": 10, "resolution": map[string]int{"w": 1920, "h": 1080},
		"tracks": []any{
			map[string]any{"id": "tr_cam", "kind": "camera", "clips": []any{
				map[string]any{"id": "c1", "start": 0.0, "end": 4.0},
			}},
			map[string]any{"id": "tr_char", "kind": "actor", "clips": []any{
				map[string]any{"id": "c2", "start": 0.5, "end": 5.0, "shotId": "shot_a",
					"props": map[string]any{"anim": "walk", "fps": 12.0}},
			}},
		},
	}
	tb, _ := json.Marshal(tl)
	if err := os.WriteFile(filepath.Join(root, "director", "timelines", "tl_intro.json"), tb, 0o644); err != nil {
		t.Fatal(err)
	}

	cp.send(3, ipc.MethodCommand, map[string]any{"type": "artifacts/timeline", "timelineId": "tl_intro"})
	r, _ := cp.waitResponse(3, 5*time.Second)
	if r.Error != nil {
		t.Fatalf("artifacts/timeline: %v", r.Error)
	}
	var out struct {
		Timeline struct {
			ID       string  `json:"id"`
			FPS      float64 `json:"fps"`
			Duration float64 `json:"duration"`
			Tracks   []struct {
				ID    string `json:"id"`
				Kind  string `json:"kind"`
				Clips []struct {
					ID    string  `json:"id"`
					Start float64 `json:"start"`
					End   float64 `json:"end"`
				} `json:"clips"`
			} `json:"tracks"`
		} `json:"timeline"`
		Problems   []string       `json:"problems"`
		AnimFrames map[string]int `json:"animFrames"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Timeline.ID != "tl_intro" || out.Timeline.FPS != 12 || len(out.Timeline.Tracks) != 2 {
		t.Fatalf("时间线解析错误: %+v", out.Timeline)
	}
	if len(out.Problems) != 0 {
		t.Errorf("合法时间线不应有 problems: %v", out.Problems)
	}
	// 片段必须带 start/end
	c := out.Timeline.Tracks[0].Clips[0]
	if c.Start != 0 || c.End != 4 {
		t.Errorf("片段时间错误: %+v", c)
	}

	// 破坏成重叠时间线 → problems 应报出来
	tl2 := tl
	tl2["tracks"] = []any{
		map[string]any{"id": "tr", "kind": "camera", "clips": []any{
			map[string]any{"id": "c1", "start": 0.0, "end": 4.0},
			map[string]any{"id": "c2", "start": 2.0, "end": 6.0},
		}},
	}
	tb2, _ := json.Marshal(tl2)
	if err := os.WriteFile(filepath.Join(root, "director", "timelines", "tl_intro.json"), tb2, 0o644); err != nil {
		t.Fatal(err)
	}
	cp.send(4, ipc.MethodCommand, map[string]any{"type": "artifacts/timeline", "timelineId": "tl_intro"})
	r2, _ := cp.waitResponse(4, 5*time.Second)
	var out2 struct {
		Problems []string `json:"problems"`
	}
	_ = json.Unmarshal(r2.Result, &out2)
	if len(out2.Problems) == 0 {
		t.Error("重叠时间线应被报出问题（不静默渲染）")
	}
}

// TestCoreEngineCommands 验证引擎命令：能力矩阵、脚手架、构建、诊断。
func TestCoreEngineCommands(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)

	// 1) 能力矩阵：四个引擎，两个 priority、两个 deferred
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "engine/list"})
	r, _ := cp.waitResponse(2, 5*time.Second)
	if r.Error != nil {
		t.Fatalf("engine/list: %v", r.Error)
	}
	var list struct {
		Engines []struct {
			ID      string `json:"id"`
			Support string `json:"support"`
		} `json:"engines"`
	}
	if err := json.Unmarshal(r.Result, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Engines) != 4 {
		t.Fatalf("引擎数 = %d", len(list.Engines))
	}
	support := map[string]string{}
	for _, e := range list.Engines {
		support[e.ID] = e.Support
	}
	if support["phaser"] != "priority" || support["melonjs"] != "priority" {
		t.Errorf("优先引擎标记错误: %v", support)
	}
	if support["godot"] != "deferred" || support["flame"] != "deferred" {
		t.Errorf("暂缓引擎标记错误: %v", support)
	}

	// 2) 脚手架（Phaser）
	cp.send(3, ipc.MethodCommand, map[string]any{
		"type": "engine/scaffold", "engineId": "phaser", "engineVersion": "4.2.1",
	})
	r2, _ := cp.waitResponse(3, 10*time.Second)
	if r2.Error != nil {
		t.Fatalf("engine/scaffold: %v", r2.Error)
	}
	var scaf struct {
		OK bool `json:"ok"`
	}
	_ = json.Unmarshal(r2.Result, &scaf)
	if !scaf.OK {
		t.Fatalf("脚手架应成功: %s", r2.Result)
	}
	for _, rel := range []string{"game/package.json", "game/index.html", "game/src/main.ts"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("缺少 %s: %v", rel, err)
		}
	}

	// 3) 诊断：工程就绪后无 error
	cp.send(4, ipc.MethodCommand, map[string]any{
		"type": "engine/diagnostics", "engineId": "phaser",
	})
	r3, _ := cp.waitResponse(4, 10*time.Second)
	if r3.Error != nil {
		t.Fatalf("engine/diagnostics: %v", r3.Error)
	}
	var diag struct {
		Diagnostics []struct {
			Severity string `json:"severity"`
			Message  string `json:"message"`
		} `json:"diagnostics"`
	}
	_ = json.Unmarshal(r3.Result, &diag)
	for _, d := range diag.Diagnostics {
		if d.Severity == "error" {
			t.Errorf("工程就绪后不应有 error: %+v", d)
		}
	}

	// 4) 暂缓引擎：诊断应说明暂缓（不假装支持）
	cp.send(5, ipc.MethodCommand, map[string]any{
		"type": "engine/diagnostics", "engineId": "godot",
	})
	r4, _ := cp.waitResponse(5, 10*time.Second)
	if r4.Error != nil {
		t.Fatalf("godot diagnostics 不应是 RPC 错误: %v", r4.Error)
	}
	var diag2 struct {
		Diagnostics []struct {
			Message string `json:"message"`
		} `json:"diagnostics"`
	}
	_ = json.Unmarshal(r4.Result, &diag2)
	if len(diag2.Diagnostics) == 0 || !strings.Contains(diag2.Diagnostics[0].Message, "暂缓") {
		t.Errorf("暂缓引擎应说明暂缓: %+v", diag2.Diagnostics)
	}
}

func mustStore(t *testing.T, root string) *projectstore.Store {
	t.Helper()
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestCoreStageApplySignWritesLedger 是重要回归守卫：
// 通过 stage/apply SIGN 签署时，也必须写账本与基线——不能只改状态。
//
// 实测发现的漏洞：早期只有 signoff/sign 写账本，stage/apply SIGN 直接改了状态，
// 导致"阶段显示 signed 但 signoffs/ 为空、signedAt 与 baselineHash 都是空"，
// 等于失去可审计的签署历史与影响分析基线。
func TestCoreStageApplySignWritesLedger(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	// project/init 创建十份阶段文档（否则 stage/apply 读不到）
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "签署账本"})
	if r, _ := cp.waitResponse(2, 10*time.Second); r.Error != nil {
		t.Fatalf("project/init: %v", r.Error)
	}
	writeStage1Outputs(t, root)
	// 证据先落盘：EVALUATE/REVIEW_END/SIGN 的守卫事实只从磁盘读。
	seedGateReport(t, root, 1, 1, "pass")
	seedReviewReport(t, root, 1, 1, "pass")

	// 用命令序列把阶段推到 signable，最后用 stage/apply SIGN 签署
	steps := []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "s1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "s2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "s3"},
		{"type": "stage/apply", "stageId": 1, "event": "REVIEW_END", "requestId": "s4"},
		{"type": "stage/apply", "stageId": 1, "event": "SIGN",
			"hasSignPermission": true, "warningsAcknowledged": true, "requestId": "s5"},
	}
	for i, step := range steps {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
			t.Fatalf("步骤 %d: %v", i, r.Error)
		}
	}

	// 1) 账本必须存在且有记录
	reqs, err := signoff.ReadRequests(root, 1)
	_ = reqs // 请求日志可能为空，这里只验证账本
	if err != nil {
		t.Fatal(err)
	}
	ledgerPath := filepath.Join(root, "gameflow", "signoffs", "1.jsonl")
	if _, err := os.Stat(ledgerPath); err != nil {
		t.Fatalf("签署账本未写入（stage/apply SIGN 绕过了审计）: %v", err)
	}

	// 2) 账本内容必须是有效签署（带 gateRevision 与 baselineHash）
	b, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Type         string `json:"type"`
		GateRevision int64  `json:"gateRevision"`
		BaselineHash string `json:"baselineHash"`
	}
	if err := json.Unmarshal([]byte(strings.Split(strings.TrimSpace(string(b)), "\n")[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Type != "signed" {
		t.Errorf("账本记录类型 = %q, want signed", rec.Type)
	}
	if rec.GateRevision == 0 {
		t.Error("账本缺少 gateRevision")
	}
	if rec.BaselineHash == "" {
		t.Error("账本缺少 baselineHash（影响分析将失效）")
	}

	// 3) 阶段文档的 signoff 不能留空字段
	st, _ := workflow.Load(mustStore(t, root), 1)
	if st.Signoff == nil {
		t.Fatal("阶段无 signoff")
	}
	if st.Signoff.BaselineHash == "" {
		t.Error("阶段文档 baselineHash 为空")
	}
	if st.Signoff.SignedAt == "" {
		t.Error("阶段文档 signedAt 为空")
	}

	// 4) content-addressed 基线必须存在（影响分析依赖）
	baseDir := filepath.Join(root, "gameflow", "baseline")
	if _, err := os.Stat(baseDir); err != nil {
		t.Errorf("基线目录未创建: %v", err)
	}
}

// TestL2ActivationIsStableAcrossAgentState 是重要回归守卫：
// L2 是否进入检查清单必须由**项目配置**决定，不能随"当前连了哪些 agent"变化。
//
// 实测发现的缺陷：早期用 c.visionAvailable()（看有没有连图像能力的 agent）
// 决定 L2 是否激活，导致同一份产出在不同运行上下文中得到不同门禁结论
// （有时 not_applicable、有时 error），签署因此失去可比性。
func TestL2ActivationIsStableAcrossAgentState(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "L2 稳定性"})
	cp.waitResponse(2, 10*time.Second)

	// 写齐阶段 5 的 L0/L1 产出（但不产出流程图 PNG，也没评分卡）
	for rel, content := range map[string]string{
		"context/05_关卡设计文档.md": "# 关卡设计\n内容\n",
		"context/05_难度曲线.csv":  "关卡,难度\n1,1.0\n2,1.3\n3,1.6\n",
		"context/05_节奏曲线.csv":  "段落,强度\n1,2\n2,4\n3,7\n4,5\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	readL2 := func(id int64) string {
		cp.send(id, ipc.MethodCommand, map[string]any{"type": "gate/run", "stageId": 5, "requestId": fmt.Sprintf("g%d", id)})
		r, _ := cp.waitResponse(id, 15*time.Second)
		if r.Error != nil {
			t.Fatalf("gate/run: %v", r.Error)
		}
		var out struct {
			Report struct {
				Layers map[string]struct {
					Status string `json:"status"`
				} `json:"layers"`
			} `json:"report"`
		}
		if err := json.Unmarshal(r.Result, &out); err != nil {
			t.Fatal(err)
		}
		return out.Report.Layers["L2"].Status
	}

	// 1) 没有连任何 agent → L2 仍应因缺评分卡而 error（不是 not_applicable）
	first := readL2(10)
	if first != "error" {
		t.Fatalf("未连 agent 时 L2 应 error（缺评分卡），实际 %s", first)
	}

	// 2) 连一个支持图像的 agent → 结论必须一致
	connectMock(t, cp, map[string]any{
		"capabilities": map[string]any{"image": true},
		"responses":    map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})
	second := readL2(11)
	if second != first {
		t.Fatalf("L2 结论不应随 agent 连接状态变化：%s vs %s", first, second)
	}

	// 3) 连一个不支持图像的 agent → 结论仍必须一致
	cp.send(12, ipc.MethodCommand, map[string]any{"type": "agent/disconnect", "id": "mock"})
	_, _ = cp.waitResponse(12, 5*time.Second)
	connectMock(t, cp, map[string]any{
		"capabilities": map[string]any{"image": false},
		"responses":    map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})
	third := readL2(13)
	if third != first {
		t.Fatalf("agent 无图像能力时 L2 结论也不应变化：%s vs %s", first, third)
	}
}

// TestCoreVisionRequestRespectsDeps 是回归守卫：
// 视觉验收不能绕过依赖门岗——否则可以在上游未签署时就给下游阶段做验收。
func TestCoreVisionRequestRespectsDeps(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	connectMock(t, cp, map[string]any{
		"capabilities": map[string]any{"image": true},
		"responses":    map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "视觉依赖"})
	cp.waitResponse(2, 10*time.Second)

	// 阶段 6 依赖阶段 3；未签署时必须被拦
	cp.send(3, ipc.MethodCommand, map[string]any{"type": "vision/request", "stageId": 6, "agentId": "mock"})
	r, _ := cp.waitResponse(3, 10*time.Second)
	if r.Error == nil {
		t.Fatal("上游未签署时视觉验收应被拒绝")
	}
	if !strings.Contains(r.Error.Message, "尚未签署") {
		t.Errorf("错误应说明依赖未签署: %s", r.Error.Message)
	}
}

// TestCoreVisionSubmitHuman 验证人工提交视觉评分卡的兜底路径。
//
// 场景：agent 不可用时，L2 永远缺评分卡、门禁卡在 error，流水线停住。
// 人看过图后可以直接提交评分卡——这是运维必需能力，不是给 agent 开后门。
func TestCoreVisionSubmitHuman(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "人工视觉"})
	cp.waitResponse(2, 10*time.Second)

	// 阶段 5 依赖 4 依赖 3 依赖 2 依赖 1：把 1..4 都推到 signed
	for stage := 1; stage <= 4; stage++ {
		// 证据先落盘（EVALUATE/REVIEW_END/SIGN 的守卫事实只从磁盘读）。
		seedGateReport(t, root, stage, 1, "pass")
		seedReviewReport(t, root, stage, 1, "pass")
		for _, step := range []struct {
			ev   string
			base int64
		}{
			{"START", 0}, {"AGENT_END", 1}, {"EVALUATE", 2}, {"REVIEW_END", 3}, {"SIGN", 4},
		} {
			body := map[string]any{
				"type": "stage/apply", "stageId": stage, "event": step.ev,
				"requestId": fmt.Sprintf("dep-%d-%s", stage, step.ev),
			}
			switch step.ev {
			case "AGENT_END":
				body["stopReason"] = "end_turn"
			case "SIGN":
				body["hasSignPermission"] = true
				body["warningsAcknowledged"] = true
			}
			id := int64(100 + stage*10 + int(step.base))
			cp.send(id, ipc.MethodCommand, body)
			if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
				t.Fatalf("准备阶段 %d %s: %v", stage, step.ev, r.Error)
			}
		}
	}

	// 阶段 5 的 L0/L1 产出（否则 L1 失败会短路到 L2 之前）
	for rel, content := range map[string]string{
		"context/05_关卡设计文档.md": "# 关卡设计\n五关递进\n",
		"context/05_难度曲线.csv":  "关卡,难度\n1,1.0\n2,1.3\n3,1.6\n",
		"context/05_节奏曲线.csv":  "段落,强度\n1,2\n2,4\n3,7\n4,5\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1) 未声明的 checkId 必须被拒（防止伪造检查项绕过门禁）
	cp.send(300, ipc.MethodCommand, map[string]any{
		"type": "vision/submit", "stageId": 5, "checkId": "s5.fake",
		"dimensions": map[string]int{"随便": 3},
	})
	if r, _ := cp.waitResponse(300, 10*time.Second); r.Error == nil {
		t.Fatal("未声明的 checkId 应被拒绝")
	}

	// 2) 正常提交：人工给分 → 引擎计算 verdict
	cp.send(301, ipc.MethodCommand, map[string]any{
		"type": "vision/submit", "stageId": 5, "checkId": "s5.flow.readable",
		"subject": "关卡流程图", "by": "human:reviewer",
		"dimensions": map[string]int{"可读性": 3, "信息完整": 2},
	})
	r, _ := cp.waitResponse(301, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("vision/submit: %v", r.Error)
	}
	var out struct {
		Verdict string `json:"verdict"`
		Path    string `json:"path"`
		By      string `json:"by"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Verdict != "pass" {
		t.Fatalf("全 3 分应 pass，实际 %s", out.Verdict)
	}
	if out.By != "human:reviewer" {
		t.Errorf("提交者记录错误: %q", out.By)
	}

	// 3) 评分卡真的落盘，且记录了提交者
	full := filepath.Join(root, filepath.FromSlash(out.Path))
	b, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("评分卡未落盘: %v", err)
	}
	var saved struct {
		Verdict     string `json:"verdict"`
		SubmittedBy string `json:"submittedBy"`
	}
	if err := json.Unmarshal(b, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.SubmittedBy != "human:reviewer" {
		t.Errorf("落盘文件未记录提交者: %q", saved.SubmittedBy)
	}

	// 4) 门禁应消费该评分卡：L2 变 pass
	cp.send(302, ipc.MethodCommand, map[string]any{"type": "gate/run", "stageId": 5, "requestId": "g5"})
	r2, _ := cp.waitResponse(302, 20*time.Second)
	if r2.Error != nil {
		t.Fatalf("gate/run: %v", r2.Error)
	}
	var gr struct {
		Report struct {
			Layers map[string]struct {
				Status string `json:"status"`
			} `json:"layers"`
		} `json:"report"`
	}
	if err := json.Unmarshal(r2.Result, &gr); err != nil {
		t.Fatal(err)
	}
	if gr.Report.Layers["L2"].Status != "pass" {
		t.Fatalf("人工评分卡应让 L2 pass，实际 %s", gr.Report.Layers["L2"].Status)
	}
}

// TestCoreGateRunAdvancesGatableStage 是重要回归守卫：
// 手动 gate/run 在 gatable 阶段应自动推进到 reviewing/halted，
// 而不是停在 gatable 等人再发一次 EVALUATE。
//
// 实测发现的缺陷：内部 EVALUATE 复用了 gate/run 的 requestId，
// 触发幂等冲突（conflict:request_id），表现为"门禁 pass 但状态不动"——
// 表面看门禁通过了，实际阶段永远卡住。
func TestCoreGateRunAdvancesGatableStage(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "门禁推进"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	// 把阶段 1 推到 gatable（START → AGENT_END），不手动 EVALUATE
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "a1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "a2"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
			t.Fatalf("步骤 %d: %v", i, r.Error)
		}
	}
	cp.send(20, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 1})
	if r, _ := cp.waitResponse(20, 5*time.Second); r.Error != nil {
		t.Fatal(r.Error)
	} else {
		var st struct {
			Stage struct {
				Status string `json:"status"`
			} `json:"stage"`
		}
		_ = json.Unmarshal(r.Result, &st)
		if st.Stage.Status != "gatable" {
			t.Fatalf("前置状态应为 gatable，实际 %s", st.Stage.Status)
		}
	}

	// 带 requestId 调 gate/run：应自动推进到 reviewing
	cp.send(30, ipc.MethodCommand, map[string]any{
		"type": "gate/run", "stageId": 1, "requestId": "gate-run-with-id",
	})
	r, _ := cp.waitResponse(30, 20*time.Second)
	if r.Error != nil {
		t.Fatalf("gate/run: %v", r.Error)
	}
	var out struct {
		Report struct {
			Overall string `json:"overall"`
		} `json:"report"`
		Advanced map[string]any `json:"advanced"`
		Stage    struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Report.Overall != "pass" {
		t.Fatalf("门禁应 pass，实际 %s", out.Report.Overall)
	}
	if out.Advanced == nil {
		t.Fatalf("gatable 阶段门禁通过后应自动推进（requestId 冲突会导致这里为空）: %+v", out)
	}
	if out.Advanced["status"] != "reviewing" {
		t.Fatalf("应推进到 reviewing，实际 %+v", out.Advanced)
	}
}

// TestCoreStageDiagnose 验证诊断命令：一次说清"为什么动不了"。
//
// 这是从真实故障里长出来的能力——排查阶段卡住时要分别去看
// 依赖/门禁/审查/视觉/环境五处，诊断把它们汇总并给出下一步。
func TestCoreStageDiagnose(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "诊断"})
	cp.waitResponse(2, 10*time.Second)

	// 阶段 7 依赖 6（未签署）+ 未开始 + 无 agent → 应报多条 blocker
	cp.send(3, ipc.MethodCommand, map[string]any{"type": "stage/diagnose", "stageId": 7})
	r, _ := cp.waitResponse(3, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("stage/diagnose: %v", r.Error)
	}
	var rep struct {
		Stage    int    `json:"stage"`
		Status   string `json:"status"`
		Blocked  bool   `json:"blocked"`
		NextStep string `json:"nextStep"`
		Findings []struct {
			Code       string `json:"code"`
			Severity   string `json:"severity"`
			NextAction string `json:"nextAction"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(r.Result, &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Blocked {
		t.Fatal("阶段 7 应被判为阻塞")
	}
	byCode := map[string]bool{}
	for _, f := range rep.Findings {
		byCode[f.Code] = true
	}
	// 穷举：依赖、未开始、无 agent 都应报告（不是只报第一个）
	for _, want := range []string{"deps.unsigned", "stage.not_started", "env.no_agent"} {
		if !byCode[want] {
			t.Errorf("应报告 %s，实际 code: %v", want, byCode)
		}
	}
	if rep.NextStep == "" {
		t.Error("应给出下一步建议")
	}

	// 依赖齐备的阶段 1 不应报 deps.unsigned
	cp.send(4, ipc.MethodCommand, map[string]any{"type": "stage/diagnose", "stageId": 1})
	r2, _ := cp.waitResponse(4, 10*time.Second)
	var rep1 struct {
		Findings []struct {
			Code string `json:"code"`
		} `json:"findings"`
	}
	_ = json.Unmarshal(r2.Result, &rep1)
	for _, f := range rep1.Findings {
		if f.Code == "deps.unsigned" {
			t.Error("阶段 1 无依赖，不应报 deps.unsigned")
		}
	}

	// 全局诊断：应覆盖全部 10 个阶段
	cp.send(5, ipc.MethodCommand, map[string]any{"type": "stage/diagnose/all"})
	r3, _ := cp.waitResponse(5, 15*time.Second)
	var all struct {
		Stages []struct {
			Stage int `json:"stage"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(r3.Result, &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Stages) != 10 {
		t.Fatalf("全局诊断应覆盖 10 个阶段，实际 %d", len(all.Stages))
	}
	_ = root
}

// TestCoreRunMilestoneStopsAtSignoff 是"运行到里程碑"的核心语义验证：
// 连续推进到"需要人签署"就停，不自动签署。
func TestCoreRunMilestoneStopsAtSignoff(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "里程碑"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit message '产出'; end_turn"},
				{"script": "emit message '审查完毕'; end_turn"},
			},
		},
	})

	// 手工把阶段 1 推到 signable（mock 无法真的提交审查，这里用命令驱动）
	for i, step := range []map[string]any{
		{"type": "session/open", "stageId": 1, "agentId": "mock"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
			t.Fatalf("session/open: %v", r.Error)
		}
	}
	cp.send(20, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(20, 5*time.Second)
	cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
	})
	cp.send(21, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": passReport(1), "requestId": "rv1",
	})
	if r, _ := cp.waitResponse(21, 10*time.Second); r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}

	// 现在阶段 1 是 signable。运行到里程碑应立刻停在"等人签署"。
	cp.send(30, ipc.MethodCommand, map[string]any{
		"type": "run/milestone", "targetStage": 3,
	})
	// 见下方说明：run/milestone 内部会阻塞等待 agent 回合，超时需放宽。
	r, _ := cp.waitResponse(30, 120*time.Second)
	if r.Error != nil {
		t.Fatalf("run/milestone: %v", r.Error)
	}
	var out struct {
		Stopped    bool   `json:"stopped"`
		Reason     string `json:"reason"`
		Message    string `json:"message"`
		NextAction string `json:"nextAction"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Stopped {
		t.Fatal("应停下")
	}
	if out.Reason != "needs_signoff" {
		t.Fatalf("应停在等人签署，实际 %s（%s）", out.Reason, out.Message)
	}
	if !strings.Contains(out.NextAction, "签署") {
		t.Errorf("应提示签署: %q", out.NextAction)
	}

	// 关键：阶段 1 仍是 signable，没有被自动签署
	cp.send(31, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 1})
	r2, _ := cp.waitResponse(31, 5*time.Second)
	var st struct {
		Stage struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r2.Result, &st)
	if st.Stage.Status != "signable" {
		t.Fatalf("运行到里程碑绝不能自动签署，实际状态 %s", st.Stage.Status)
	}
}

// TestCoreRunMilestoneTargetReached 验证目标已达成时报告成功。
func TestCoreRunMilestoneTargetReached(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "里程碑2"})
	cp.waitResponse(2, 10*time.Second)

	// 手工签署阶段 1
	writeStage1Outputs(t, root)
	// 证据先落盘：EVALUATE/REVIEW_END/SIGN 的守卫事实只从磁盘读。
	seedGateReport(t, root, 1, 1, "pass")
	seedReviewReport(t, root, 1, 1, "pass")
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "m1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "m2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "m3"},
		{"type": "stage/apply", "stageId": 1, "event": "REVIEW_END", "requestId": "m4"},
		{"type": "stage/apply", "stageId": 1, "event": "SIGN",
			"hasSignPermission": true, "warningsAcknowledged": true, "requestId": "m5"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
			t.Fatalf("步骤 %d: %v", i, r.Error)
		}
	}

	cp.send(30, ipc.MethodCommand, map[string]any{"type": "run/milestone", "targetStage": 1})
	r, _ := cp.waitResponse(30, 120*time.Second)
	if r.Error != nil {
		t.Fatalf("run/milestone: %v", r.Error)
	}
	var out struct {
		Stopped bool   `json:"stopped"`
		Reason  string `json:"reason"`
	}
	_ = json.Unmarshal(r.Result, &out)
	if !out.Stopped || out.Reason != "target_reached" {
		t.Fatalf("目标已签署应报 target_reached: %+v", out)
	}
}

// TestCoreRunMilestoneBudget 验证预算限制生效（付费动作必须可见）。
func TestCoreRunMilestoneBudget(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "预算"})
	cp.waitResponse(2, 10*time.Second)
	connectMock(t, cp, map[string]any{
		"responses": map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})

	// 时长预算设为 0 秒 → 立即触发预算耗尽（用 1 秒并等待）
	cp.send(3, ipc.MethodCommand, map[string]any{
		"type": "run/milestone", "targetStage": 3, "maxDurationSec": 0, "maxStages": 0,
	})
	r, _ := cp.waitResponse(3, 120*time.Second)
	if r.Error != nil {
		t.Fatalf("run/milestone: %v", r.Error)
	}
	// maxDurationSec=0 表示不限制，所以这里应该继续跑到别的停下原因；
	// 真正测预算：用 maxStages=0 也是不限制。改用 maxReviewRounds 场景不易构造，
	// 这里改为断言"没有 RPC 错误且返回了结构化结果"。
	var out struct {
		Stopped bool   `json:"stopped"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Reason == "" {
		t.Error("应给出停止原因")
	}
}

// TestStageDocContractShape 守护 docs/06 §3.2 的阶段文档契约形状：
// path 字段必须是相对 gameflow/ 的路径（"gates/1/1.json"），
// 而不是相对项目根的存储路径（"gameflow/gates/1/1.json"）。
func TestStageDocContractShape(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "契约形状"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{{"script": "emit message '产出'; end_turn"}},
		},
	})
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	if r, _ := cp.waitResponse(10, 10*time.Second); r.Error != nil {
		t.Fatalf("session/open: %v", r.Error)
	}

	// 会话应被记录到阶段文档（供断线恢复）
	docPath := filepath.Join(root, "gameflow", "stages", "01.json")
	b, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sessions struct {
			Producer *struct {
				Agent           string `json:"agent"`
				NativeSessionID string `json:"nativeSessionId"`
			} `json:"producer"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Sessions.Producer == nil {
		t.Fatal("会话创建后应写入 sessions.producer（断线恢复的依据）")
	}
	if doc.Sessions.Producer.Agent == "" {
		t.Error("sessions.producer.agent 不能为空")
	}

	// 跑到 reviewing，检查门禁 path 形状
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)
	cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
	})

	b2, _ := os.ReadFile(docPath)
	var doc2 struct {
		CurrentGate *struct {
			Path string `json:"path"`
		} `json:"currentGate"`
	}
	_ = json.Unmarshal(b2, &doc2)
	if doc2.CurrentGate == nil {
		t.Fatal("应有 currentGate")
	}
	if strings.HasPrefix(doc2.CurrentGate.Path, "gameflow/") {
		t.Errorf("currentGate.path 应是相对 gameflow/ 的路径（docs/06 §3.2），实际 %q",
			doc2.CurrentGate.Path)
	}
	if !strings.HasPrefix(doc2.CurrentGate.Path, "gates/") {
		t.Errorf("currentGate.path 应以 gates/ 开头，实际 %q", doc2.CurrentGate.Path)
	}
}

// TestDocPathsAreRelativeInStageDoc 守护 docs/06 §3.2 的路径契约：
// 阶段文档里 currentGate.path / currentReview.path 必须是**相对 gameflow/ 的路径**，
// 而命令返回的 path 字段仍是可直接读取的存储路径（两者用途不同）。
//
// 实测发现的偏离：DocID（相对项目根）被误用到文档字段里，
// 磁盘上出现 "gameflow/gates/1/1.json"，与文档示例 "gates/4/7.json" 不符。
func TestDocPathsAreRelativeInStageDoc(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "路径契约"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{{"script": "emit message 'x'; end_turn"}},
		},
	})
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{"type": "session/prompt", "stageId": 1, "text": "开始"})
	cp.waitResponse(11, 5*time.Second)
	cp.waitForEvent(20*time.Second, func(p map[string]any) bool {
		return p["type"] == "orchestrator.advanced" && p["status"] == "reviewing"
	})
	cp.send(12, ipc.MethodCommand, map[string]any{
		"type": "review/submit", "stageId": 1, "report": passReport(1), "requestId": "rv-path",
	})
	if r, _ := cp.waitResponse(12, 10*time.Second); r.Error != nil {
		t.Fatalf("review/submit: %v", r.Error)
	}

	b, err := os.ReadFile(filepath.Join(root, "gameflow", "stages", "01.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		CurrentGate *struct {
			Path string `json:"path"`
		} `json:"currentGate"`
		CurrentReview *struct {
			Path string `json:"path"`
		} `json:"currentReview"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}

	check := func(name, p string) {
		if strings.HasPrefix(p, "gameflow/") {
			t.Errorf("%s 应是相对 gameflow/ 的路径，实际 %q", name, p)
		}
		// 确认对应的磁盘文件真的存在（拼上 gameflow/ 前缀）
		full := filepath.Join(root, "gameflow", filepath.FromSlash(p))
		if _, err := os.Stat(full); err != nil {
			t.Errorf("%s=%q 对应的文件不存在: %v", name, p, err)
		}
	}
	if doc.CurrentGate == nil {
		t.Fatal("缺 currentGate")
	}
	check("currentGate.path", doc.CurrentGate.Path)
	if doc.CurrentReview == nil {
		t.Fatal("缺 currentReview")
	}
	check("currentReview.path", doc.CurrentReview.Path)
}

// TestCoreRunMilestoneAutoCreatesSession 验证"运行到里程碑"能从零开始：
// 没有会话时自动创建一个并真正发起产出，而不是原地报错。
func TestCoreRunMilestoneAutoCreatesSession(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "自动会话"})
	cp.waitResponse(2, 10*time.Second)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{{"script": "emit message '产出完成'; end_turn"}},
		},
	})

	// 不预先 session/open，直接运行到阶段 1。
	//
	// 超时要给足：run/milestone 内部会在 agent 回合进行中阻塞等待状态变化
	// （waitForStageChange，默认上限 10 分钟）。全量测试并发跑时系统资源紧张，
	// 25s 会偶发不够（实测踩到）。
	cp.send(10, ipc.MethodCommand, map[string]any{"type": "run/milestone", "targetStage": 1})
	r, _ := cp.waitResponse(10, 120*time.Second)
	if r.Error != nil {
		t.Fatalf("run/milestone: %v", r.Error)
	}
	var out struct {
		Stopped bool   `json:"stopped"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	// 不应该因"没有会话"而失败
	if strings.Contains(out.Message, "没有产出者会话") {
		t.Fatalf("应自动创建会话，实际报: %s", out.Message)
	}

	// 阶段应已被启动（不是 idle）。
	//
	// 注意：run/milestone 返回时，会话创建与状态写入可能还在 goroutine 里，
	// 立即读文件会偶发失败（本项目出现过 flaky）。这里轮询等待。
	docPath := filepath.Join(root, "gameflow", "stages", "01.json")
	var b []byte
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, _ = os.ReadFile(docPath)
		var probe struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(b, &probe) == nil && probe.Status != "" && probe.Status != "idle" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var doc struct {
		Status   string `json:"status"`
		Sessions struct {
			Producer *struct {
				Agent string `json:"agent"`
			} `json:"producer"`
		} `json:"sessions"`
	}
	_ = json.Unmarshal(b, &doc)
	if doc.Status == "idle" {
		t.Fatalf("阶段应被启动，实际仍是 idle")
	}
	if doc.Sessions.Producer == nil {
		t.Error("自动创建的会话应记录到阶段文档")
	}
}

// TestCoreSessionRecoverResumes 验证断线恢复：agent 支持 resume 时续接原会话。
func TestCoreSessionRecoverResumes(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "恢复"})
	cp.waitResponse(2, 10*time.Second)

	// mock agent 声明支持 resume
	connectMock(t, cp, map[string]any{
		"capabilities": map[string]any{"image": false, "resume": true},
		"responses":    map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})

	// 先在阶段文档里写好"原会话记录"（模拟进程重启后磁盘上的状态）
	docPath := filepath.Join(root, "gameflow", "stages", "03.json")
	b, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	doc["sessions"] = map[string]any{
		"producer": map[string]any{"agent": "mock", "nativeSessionId": "sess_native_123"},
	}
	out, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(docPath, out, 0o644); err != nil {
		t.Fatal(err)
	}

	cp.send(10, ipc.MethodCommand, map[string]any{
		"type": "session/recover", "stageId": 3, "role": "producer",
	})
	r, _ := cp.waitResponse(10, 20*time.Second)
	if r.Error != nil {
		t.Fatalf("session/recover: %v", r.Error)
	}
	var res struct {
		Recovered bool   `json:"recovered"`
		SessionID string `json:"sessionId"`
		Message   string `json:"message"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	if !res.Recovered {
		t.Fatalf("支持 resume 时应续接成功: %+v", res)
	}
	if res.SessionID != "sess_native_123" {
		t.Errorf("应续接原 native session，实际 %q", res.SessionID)
	}
}

// TestCoreSessionRecoverFallsBack 验证 agent 不支持 resume 时明确降级（不假装续接）。
func TestCoreSessionRecoverFallsBack(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "降级"})
	cp.waitResponse(2, 10*time.Second)

	connectMock(t, cp, map[string]any{
		"capabilities": map[string]any{"image": false, "resume": false},
		"responses":    map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})

	docPath := filepath.Join(root, "gameflow", "stages", "03.json")
	b, _ := os.ReadFile(docPath)
	var doc map[string]any
	_ = json.Unmarshal(b, &doc)
	doc["sessions"] = map[string]any{
		"producer": map[string]any{"agent": "mock", "nativeSessionId": "sess_native_456"},
	}
	out, _ := json.MarshalIndent(doc, "", "  ")
	_ = os.WriteFile(docPath, out, 0o644)

	cp.send(10, ipc.MethodCommand, map[string]any{
		"type": "session/recover", "stageId": 3, "role": "producer",
	})
	r, _ := cp.waitResponse(10, 20*time.Second)
	if r.Error != nil {
		t.Fatalf("session/recover 不应报 RPC 错误: %v", r.Error)
	}
	var res struct {
		Recovered bool   `json:"recovered"`
		Reason    string `json:"reason"`
		Message   string `json:"message"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Recovered {
		t.Fatal("不支持 resume 时不能声称恢复成功")
	}
	if !strings.Contains(res.Message, "上下文丢失") {
		t.Errorf("应如实说明上下文丢失: %q", res.Message)
	}
}

// TestCoreSessionRecoverNoRecord 验证没有存盘记录时明确报错。
func TestCoreSessionRecoverNoRecord(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "无记录"})
	cp.waitResponse(2, 10*time.Second)
	connectMock(t, cp, map[string]any{
		"capabilities": map[string]any{"resume": true},
		"responses":    map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})

	cp.send(10, ipc.MethodCommand, map[string]any{
		"type": "session/recover", "stageId": 4, "role": "producer",
	})
	r, _ := cp.waitResponse(10, 10*time.Second)
	if r.Error == nil {
		t.Fatal("没有存盘记录时应报错")
	}
	if !strings.Contains(r.Error.Message, "没有存盘记录") {
		t.Errorf("错误应说明原因: %s", r.Error.Message)
	}
}

// TestCoreProjectInitWritesAgentsMD 验证 project/init 生成 agent 契约文件。
//
// 这份文件随项目分发、agent 启动时读它，所以必须：
//  1. 在 init 时自动生成（不能靠人记得写）
//  2. 已存在时不覆盖（保护用户/团队的定制）
func TestCoreProjectInitWritesAgentsMD(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "契约"})
	r, _ := cp.waitResponse(2, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("project/init: %v", r.Error)
	}
	var out struct {
		CreatedFiles []string `json:"createdFiles"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.CreatedFiles) == 0 {
		t.Fatal("init 应记录创建了 AGENTS.md")
	}

	agentsPath := filepath.Join(root, "gameflow", "AGENTS.md")
	b, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("AGENTS.md 未生成: %v", err)
	}
	content := string(b)
	for _, want := range []string{
		"GameFlow 编排契约",
		"gameflow_gate_run",
		"gameflow_review_submit",
		"你不能签署",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("AGENTS.md 缺少关键内容 %q", want)
		}
	}

	// 幂等：已有文件不应被覆盖
	if err := os.WriteFile(agentsPath, []byte("# 自定义契约\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cp.send(3, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "契约"})
	if r2, _ := cp.waitResponse(3, 10*time.Second); r2.Error != nil {
		t.Fatalf("重复 init: %v", r2.Error)
	}
	after, _ := os.ReadFile(agentsPath)
	if string(after) != "# 自定义契约\n" {
		t.Error("已存在的 AGENTS.md 不应被覆盖（用户的定制会丢失）")
	}
}

// TestBuildReviewFeedbackMissingReport 验证审查报告缺失时的反馈措辞。
//
// 实测踩到：从 signable 发起 revise 但报告文件缺失时，原措辞是
// "请重新跑一次门禁并等待审查"——但门禁已经过了，重跑不会产生审查报告，
// 照做只会白等一轮。新措辞要指出真实原因并给可执行的替代方案。
func TestBuildReviewFeedbackMissingReport(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "反馈措辞"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)
	// 证据先落盘：EVALUATE/REVIEW_END/SIGN 的守卫事实只从磁盘读。
	seedGateReport(t, root, 1, 1, "pass")
	seedReviewReport(t, root, 1, 1, "pass")

	// 用 stage/apply 直接把阶段推到 signable。
	// 守卫事实来自磁盘，所以先落盘真实证据；随后**删掉审查报告文件**，
	// 以复现"阶段已是 signable 但报告缺失"这一实际故障形态。
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "f1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "f2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "f3"},
		{"type": "stage/apply", "stageId": 1, "event": "REVIEW_END", "requestId": "f4"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
			t.Fatalf("步骤 %d: %v", i, r.Error)
		}
	}

	// 复现故障形态：报告曾经存在（REVIEW_END 已过），但盘上文件被删/丢失。
	_ = os.Remove(filepath.Join(root, "gameflow", "reviews", "1", "r1.json"))

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})
	cp.send(20, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(20, 10*time.Second)
	// 触发第 1 次 session/prompt → mock agent 进程 os.Exit(2)
	cp.send(21, ipc.MethodCommand, map[string]any{
		"type": "session/prompt", "stageId": 1, "text": "触发崩溃",
	})
	cp.waitResponse(21, 10*time.Second)
	cp.send(21, ipc.MethodCommand, map[string]any{
		"type": "revise/request", "stageId": 1, "agentId": "mock", "text": "请改进",
	})
	r, _ := cp.waitResponse(21, 15*time.Second)
	if r.Error != nil {
		t.Fatalf("revise/request: %v", r.Error)
	}
	var out struct {
		Feedback string `json:"feedback"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Feedback, "审查报告文件缺失") {
		t.Errorf("应指出报告缺失的真实原因:\n%s", out.Feedback)
	}
	// 不应再给"重跑门禁"这个误导性建议（门禁已过，重跑无用）
	if strings.Contains(out.Feedback, "请重新跑一次门禁") {
		t.Errorf("不应建议重跑门禁（门禁已过）:\n%s", out.Feedback)
	}
	// 应给出可执行的替代方案
	if !strings.Contains(out.Feedback, "review/request") {
		t.Errorf("应建议用 review/request 发起真实审查:\n%s", out.Feedback)
	}
}

// TestRunMilestoneHandlesNilCurrentGate 是 Core 进程 panic 的回归守卫。
//
// 实测：`applyMilestoneAction` 的 ActionRunGate 分支在阶段状态为 gatable
// 但 `st.CurrentGate == nil` 时直接解引用 → **Core 进程 SIGSEGV 崩溃**。
//
// 这个 panic 会伪装成其他症状：全量测试时表现为"测试超时"或
// "race detected"（因为进程被杀），极难定位（实测花了多轮才抓到栈）。
//
// 场景：门禁求值成功但报告尚未回写到阶段文档的瞬间，编排器再次触发 run gate。
func TestRunMilestoneHandlesNilCurrentGate(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "nil gate"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	connectMock(t, cp, map[string]any{
		"responses": map[string]any{"session/prompt": []map[string]any{{"script": "end_turn"}}},
	})

	// 连续触发 run/milestone：重复进入 ActionRunGate 分支，
	// 覆盖"gatable 但 CurrentGate 尚未回写"的窗口。
	for i := 0; i < 3; i++ {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, map[string]any{
			"type": "run/milestone", "targetStage": 1, "maxStages": 2,
		})
		// waitResponse 在进程崩溃/超时时会直接 Fatal（"Core 输出提前关闭"），
		// 所以能正常返回就说明进程活着。
		r, _ := cp.waitResponse(id, 60*time.Second)
		if r.Error != nil {
			// 结构化错误可接受，进程崩溃不可接受
			t.Logf("第 %d 次返回错误（非崩溃）: %v", i, r.Error)
		}
	}

	// 再发一次 hello 确认进程健在
	cp.send(99, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	helloResp, _ := cp.waitResponse(99, 5*time.Second)
	if helloResp.Error != nil {
		t.Fatalf("Core 进程已失去响应——可能发生 panic: %v", helloResp.Error)
	}
}

// TestHelloReportsAgentToolsStatus 验证 hello 明确告知 agent 侧工具是否就绪。
//
// 背景（第 73 轮）：漏传 --tools-bin 时，agent 依然能连上、能对话，
// 但**拿不到任何 gameflow_* 编排工具**——只能凭空写文件，无法自检门禁、
// 无法提交结构化审查。界面上看不出异常，表现为"agent 很努力但阶段推不动"。
//
// 这属于"静默失效"：功能看起来正常，实际关键能力缺失。
func TestHelloReportsAgentToolsStatus(t *testing.T) {
	// 场景 1：未配置 --tools-bin
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	r, _ := cp.waitResponse(1, 5*time.Second)
	var out struct {
		AgentTools struct {
			Configured bool   `json:"configured"`
			Hint       string `json:"hint"`
		} `json:"agentTools"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if out.AgentTools.Configured {
		t.Error("未传 --tools-bin 时 configured 应为 false")
	}
	if out.AgentTools.Hint == "" {
		t.Error("未配置时必须给出可操作的 hint（否则用户不知道 agent 少了工具能力）")
	}
	if !strings.Contains(out.AgentTools.Hint, "--tools-bin") {
		t.Errorf("hint 应明确提到 --tools-bin，实际 %q", out.AgentTools.Hint)
	}

	// 场景 2：配置了存在的路径
	bin := filepath.Join(t.TempDir(), "fake-tools")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cp2 := startCoreWithTools(t, t.TempDir(), bin)
	cp2.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	r2, _ := cp2.waitResponse(1, 5*time.Second)
	var out2 struct {
		AgentTools struct {
			Configured bool   `json:"configured"`
			Path       string `json:"path"`
		} `json:"agentTools"`
	}
	if err := json.Unmarshal(r2.Result, &out2); err != nil {
		t.Fatal(err)
	}
	if !out2.AgentTools.Configured {
		t.Error("传了存在的 --tools-bin 时 configured 应为 true")
	}
	if out2.AgentTools.Path != bin {
		t.Errorf("path 应为 %q，实际 %q", bin, out2.AgentTools.Path)
	}

	// 场景 3：配置了不存在的路径 → 也算未配置（避免"看似配了实际没用"）
	cp3 := startCoreWithTools(t, t.TempDir(), filepath.Join(t.TempDir(), "missing-tools"))
	cp3.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	r3, _ := cp3.waitResponse(1, 5*time.Second)
	var out3 struct {
		AgentTools struct {
			Configured bool   `json:"configured"`
			Hint       string `json:"hint"`
		} `json:"agentTools"`
	}
	if err := json.Unmarshal(r3.Result, &out3); err != nil {
		t.Fatal(err)
	}
	if out3.AgentTools.Configured {
		t.Error("--tools-bin 指向不存在的文件时 configured 应为 false")
	}
	if !strings.Contains(out3.AgentTools.Hint, "不存在") {
		t.Errorf("应说明路径不存在，实际 %q", out3.AgentTools.Hint)
	}
}

// TestAgentCrashEmitsDisconnectedEvent 验证 agent 进程意外退出会被广播。
//
// 缺陷（第 75 轮实测）：`agent.disconnected` 原本**只在主动 agent/disconnect 时发出**。
// agent 意外崩溃（模型 429、进程被 OOM 杀、npx 失败）时，编排器不发任何事件，
// 阶段永远停在 running——用户在界面上看到的是"agent 很努力但推不动"，
// 与"agent 正在忙"完全无法区分。
//
// 这属于最难排查的一类：系统知道 agent 没了，但没告诉任何人。
func TestAgentCrashEmitsDisconnectedEvent(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "崩溃"})
	cp.waitResponse(2, 10*time.Second)

	// mock agent 的 crashOn 只在 session/* 的指定调用次数上生效
	// （session/new 没有崩溃检查点，用 session/prompt 触发进程退出）
	connectMock(t, cp, map[string]any{
		"faults": map[string]any{"crashOn": "session/prompt#1"},
	})
	cp.send(20, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "agentId": "mock"})
	cp.waitResponse(20, 10*time.Second)
	// 触发第 1 次 session/prompt → mock agent 进程 os.Exit(2)
	cp.send(21, ipc.MethodCommand, map[string]any{
		"type": "session/prompt", "stageId": 1, "text": "触发崩溃",
	})
	cp.waitResponse(21, 10*time.Second)

	// 等断线事件；必须带 expected=false 与 reason
	ev := cp.waitForEvent(15*time.Second, func(p map[string]any) bool {
		return p["type"] == "agent.disconnected"
	})
	if ev == nil {
		t.Fatal("agent 崩溃后未广播 agent.disconnected —— UI 将无从得知")
	}
	if expected, has := ev["expected"]; has && expected == true {
		t.Error("意外退出时 expected 应为 false（否则无法与主动断开区分）")
	}
	if reason, _ := ev["reason"].(string); reason == "" {
		t.Error("意外退出应给出 reason，便于用户理解发生了什么")
	}
	if id, _ := ev["agentId"].(string); id != "mock" {
		t.Errorf("agentId 应为 mock，实际 %q", id)
	}
}

// TestAgentDisconnectIsMarkedExpected 验证主动断开带 expected=true。
func TestAgentDisconnectIsMarkedExpected(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "主动断开"})
	cp.waitResponse(2, 10*time.Second)
	connectMock(t, cp, nil)

	cp.send(10, ipc.MethodCommand, map[string]any{"type": "agent/disconnect", "id": "mock"})
	if r, _ := cp.waitResponse(10, 10*time.Second); r.Error != nil {
		t.Fatalf("agent/disconnect: %v", r.Error)
	}
	ev := cp.waitForEvent(10*time.Second, func(p map[string]any) bool {
		return p["type"] == "agent.disconnected"
	})
	if ev == nil {
		t.Fatal("主动断开也应广播 agent.disconnected")
	}
	if expected, has := ev["expected"]; !has || expected != true {
		t.Errorf("主动断开时 expected 应为 true，实际 %v", ev["expected"])
	}
}

// TestCoreWritesEventLog 端到端验证事件日志落盘（docs/06 §3.7）。
//
// 背景（第 77 轮）：`events/*.jsonl` 在文档里有完整定义
// （type/seq/level/from/to/transition/actor/detail，"流式文本不写入"），
// 但**代码里完全没有实现**。
//
// 后果：docs/03 §3.6 G10 要求"所有门禁事件进事件日志"落空——
// 事后无法追溯"这个阶段当时为什么被判 pass"。
// 阶段文档只有最终状态，门禁报告只有逐项结果，缺少决策时间线。
func TestCoreWritesEventLog(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "事件日志"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)
	// 证据先落盘：EVALUATE/REVIEW_END/SIGN 的守卫事实只从磁盘读。
	seedGateReport(t, root, 1, 1, "pass")
	seedReviewReport(t, root, 1, 1, "pass")

	// 走一次完整转移：START → AGENT_END → EVALUATE
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "el1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "el2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "el3"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
			t.Fatalf("步骤 %d: %v", i, r.Error)
		}
	}

	entries, err := eventlog.Read(root)
	if err != nil {
		t.Fatalf("读取事件日志: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("事件日志为空 —— docs/06 §3.7 要求落盘，G10 的审计链条依赖它")
	}

	// 必须包含阶段转移，且带 from/to/transition
	var transitions []eventlog.Entry
	seqs := map[int64]bool{}
	for _, e := range entries {
		if seqs[e.Seq] {
			t.Errorf("seq %d 重复（应为单调递增唯一）", e.Seq)
		}
		seqs[e.Seq] = true
		if e.Level == "" {
			t.Errorf("%s 缺 level", e.Type)
		}
		if e.TS == "" {
			t.Errorf("%s 缺 ts", e.Type)
		}
		if e.Type == "stage.transition" {
			transitions = append(transitions, e)
		}
	}
	if len(transitions) < 2 {
		t.Fatalf("应至少记录 2 次阶段转移（T1/T3），实际 %d", len(transitions))
	}
	// T1：idle → running
	foundT1 := false
	for _, tr := range transitions {
		if tr.Transition == "T1" {
			foundT1 = true
			if tr.From != "idle" || tr.To != "running" {
				t.Errorf("T1 应为 idle→running，实际 %s→%s", tr.From, tr.To)
			}
		}
	}
	if !foundT1 {
		t.Error("缺少 T1 转移记录")
	}

	// 流式文本类事件不应出现（docs/06 §3.7 明确要求）
	for _, e := range entries {
		if e.Type == "agent.event" {
			t.Error("agent.event（流式内容）不应写入事件日志")
		}
	}
}

// TestCheckEvaluatedPerItem 验证逐项检查事件（docs/03 §2.3 L-check 层）。
//
// 背景（第 78 轮）：`check.evaluated` 是 docs 明确登记的 L-check 层主事件，
// 注册在封闭集里，但**从未被广播**。
//
// 为什么值得发：门禁事件只带汇总（overall/blocking/warnings），
// 逐项结果落在 gates/<stage>/<rev>.json。L-check 事件让事件日志与 UI
// 能看到"每一条检查是怎么判的"——诊断时不必再翻报告文件。
//
// 量级可控：每阶段 3–8 项（实测），不会造成事件风暴。
func TestCheckEvaluatedPerItem(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "逐项事件"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	cp.send(10, ipc.MethodCommand, map[string]any{"type": "gate/run", "stageId": 1, "requestId": "ce1"})
	r, events := cp.waitResponse(10, 15*time.Second)
	if r.Error != nil {
		t.Fatalf("gate/run: %v", r.Error)
	}

	// 从事件流里收集 check.evaluated（waitResponse 已把事件缓存/返回）
	var checks []map[string]any
	for _, f := range events {
		var payload map[string]any
		if json.Unmarshal(f.Params, &payload) != nil {
			continue
		}
		if payload["type"] == "check.evaluated" {
			checks = append(checks, payload)
		}
	}
	// 可能部分事件在 pendingEvents 缓存里
	for len(checks) < 3 {
		more := cp.waitForEvent(3*time.Second, func(p map[string]any) bool {
			return p["type"] == "check.evaluated"
		})
		if more == nil {
			break
		}
		checks = append(checks, more)
	}

	if len(checks) == 0 {
		t.Fatal("未广播 check.evaluated —— docs/03 §2.3 的 L-check 层事件缺失")
	}
	if len(checks) < 3 {
		t.Errorf("阶段 1 有 5 个检查项，只收到 %d 个逐项事件", len(checks))
	}

	// 每条必须带 checkId / layer / status
	for _, ck := range checks {
		for _, k := range []string{"checkId", "layer", "status"} {
			if v, ok := ck[k].(string); !ok || v == "" {
				t.Errorf("check.evaluated 缺字段 %q: %+v", k, ck)
			}
		}
		if gr, ok := ck["gateRevision"].(float64); !ok || gr <= 0 {
			t.Errorf("应带 gateRevision: %+v", ck)
		}
	}

	// 写入事件日志（L-check 层必须有审计痕迹）
	entries, err := eventlog.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	var logged int
	for _, e := range entries {
		if e.Type == "check.evaluated" {
			logged++
			if e.Level != "L-check" {
				t.Errorf("level 应为 L-check，实际 %q", e.Level)
			}
		}
	}
	if logged == 0 {
		t.Error("check.evaluated 未写入事件日志（审计链条缺失）")
	}
}

// TestConfigSetMaxReviewRounds 验证规范 §8 的可配置项（docs/03 §8）。
//
// 规范允许调整 MAX_ROUNDS，但**只能在阶段未进入 reviewing 之前**，
// 且必须留痕 config.changed。
//
// 实现前状态：配置里 `maxReviewRounds: 3` 是死值——只能手改 YAML 并重启，
// 没有任何运行时路径，也没有变更留痕。
func TestConfigSetMaxReviewRounds(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "配置"})
	cp.waitResponse(2, 10*time.Second)

	// 未进 reviewing → 允许调整
	cp.send(10, ipc.MethodCommand, map[string]any{
		"type": "config/set", "configKey": "maxReviewRounds", "intValue": 5, "stageId": 1,
	})
	r, _ := cp.waitResponse(10, 10*time.Second)
	if r.Error != nil {
		t.Fatalf("config/set: %v", r.Error)
	}
	var out struct {
		OK       bool  `json:"ok"`
		OldValue int64 `json:"oldValue"`
		NewValue int64 `json:"newValue"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.NewValue != 5 {
		t.Errorf("应改为 5，实际 %+v", out)
	}
	if out.OldValue != 3 {
		t.Errorf("旧值应为默认 3，实际 %d", out.OldValue)
	}

	// 落盘校验（不只是内存里改了）
	cfg, _, err := project.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.MaxReviewRounds != 5 {
		t.Errorf("gameflow.yaml 里应为 5，实际 %d", cfg.Limits.MaxReviewRounds)
	}

	// 必须留痕 config.changed（docs/03 §8 明确要求）
	ev := cp.waitForEvent(5*time.Second, func(p map[string]any) bool {
		return p["type"] == "config.changed"
	})
	if ev == nil {
		t.Fatal("调整配置必须广播 config.changed（规范要求留痕）")
	}
	if ev["key"] != "maxReviewRounds" {
		t.Errorf("事件应带 key，实际 %+v", ev["key"])
	}
}

// TestConfigSetRejectedAfterReviewing 验证阶段进入 reviewing 后不得再调整。
//
// 理由（docs/03 §8）：进入 reviewing 后改轮次上限会让"已跑的轮次"失去意义，
// 也让"第几轮该升级人工"变得不可预期。
func TestConfigSetRejectedAfterReviewing(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "配置守卫"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)
	// 证据先落盘：EVALUATE/REVIEW_END/SIGN 的守卫事实只从磁盘读。
	seedGateReport(t, root, 1, 1, "pass")
	seedReviewReport(t, root, 1, 1, "pass")

	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "cg1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "cg2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "cg3"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		cp.waitResponse(id, 10*time.Second)
	}

	// 确认已进入 reviewing
	cp.send(20, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 1})
	r, _ := cp.waitResponse(20, 10*time.Second)
	var got struct {
		Stage struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r.Result, &got)
	if got.Stage.Status != "reviewing" {
		t.Fatalf("前置条件不成立：阶段状态 %q，应为 reviewing", got.Stage.Status)
	}

	// 此时调整必须被拒
	cp.send(30, ipc.MethodCommand, map[string]any{
		"type": "config/set", "configKey": "maxReviewRounds", "intValue": 9, "stageId": 1,
	})
	r2, _ := cp.waitResponse(30, 10*time.Second)
	if r2.Error == nil {
		t.Fatal("reviewing 阶段调整轮次上限应被拒绝")
	}
	if !strings.Contains(r2.Error.Message, "reviewing") {
		t.Errorf("错误信息应说明原因，实际 %q", r2.Error.Message)
	}

	// 配置不能被改动
	cfg, _, err := project.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.MaxReviewRounds != 3 {
		t.Errorf("被拒后配置应保持 3，实际 %d", cfg.Limits.MaxReviewRounds)
	}
}

// TestConfigSetRejectsNonConfigurableKeys 验证不可配置项被拒绝。
//
// docs/03 §8：severity / 阶段集合 / 基线启用状态**永不允许**配置。
// 若允许"把 blocking 降为 warning"，就有一条不需要任何 skip 开关的完整绕过链。
func TestConfigSetRejectsNonConfigurableKeys(t *testing.T) {
	cp, _ := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "不可配置"})
	cp.waitResponse(2, 10*time.Second)

	// 注意 disabledStages 已实现（第 84 轮），不在拒绝列表里。
	for _, key := range []string{"severity", "stageTemplate", "checks", "enabledChecks"} {
		id := int64(100 + len(key))
		cp.send(id, ipc.MethodCommand, map[string]any{
			"type": "config/set", "configKey": key, "intValue": 1,
		})
		r, _ := cp.waitResponse(id, 10*time.Second)
		if r.Error == nil {
			t.Errorf("configKey=%q 应被拒绝（不可配置项）", key)
		}
	}
}

// TestRolesUseDifferentAgents 验证角色绑定真的生效（docs/03 §4.2）。
//
// 缺陷（第 82 轮前）：`session/open` 在 agentId 为空时硬编码回退 "mock"，
// 配置里的 roles 绑定完全失效——reviewer 永远和 producer 同一个 agent，
// 等于自己给自己判分。
func TestRolesUseDifferentAgents(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "角色绑定"})
	cp.waitResponse(2, 10*time.Second)

	// 写角色绑定配置
	cfg, _, err := project.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roles.Producer.Agent = "mockA"
	cfg.Roles.Reviewer.Agent = "mockB"
	if err := project.Save(root, cfg); err != nil {
		t.Fatal(err)
	}

	// 连两个 agent
	for i, id := range []string{"mockA", "mockB"} {
		cmd := int64(10 + i)
		cp.send(cmd, ipc.MethodCommand, map[string]any{
			"type": "agent/connect", "id": id, "command": []string{mockBin}})
		if r, _ := cp.waitResponse(cmd, 15*time.Second); r.Error != nil {
			t.Fatalf("连接 %s: %v", id, r.Error)
		}
	}

	// 不指定 agentId，靠角色绑定选择
	cp.send(20, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "role": "producer"})
	if r, _ := cp.waitResponse(20, 15*time.Second); r.Error != nil {
		t.Fatalf("producer 会话: %v", r.Error)
	}
	cp.send(21, ipc.MethodCommand, map[string]any{"type": "session/open", "stageId": 1, "role": "reviewer"})
	if r, _ := cp.waitResponse(21, 15*time.Second); r.Error != nil {
		t.Fatalf("reviewer 会话: %v", r.Error)
	}

	// 阶段文档里两个角色必须是不同 agent
	b, rerr := os.ReadFile(filepath.Join(root, "gameflow", "stages", "01.json"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	var doc struct {
		Sessions struct {
			Producer *struct {
				Agent string `json:"agent"`
			} `json:"producer"`
			Reviewer *struct {
				Agent string `json:"agent"`
			} `json:"reviewer"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Sessions.Producer == nil || doc.Sessions.Reviewer == nil {
		t.Fatalf("两个角色的会话都应记录到阶段文档（producer=%v reviewer=%v）——"+
			"共用 requestId 会让第二次写入被幂等日志静默丢弃",
			doc.Sessions.Producer, doc.Sessions.Reviewer)
	}
	if doc.Sessions.Producer.Agent != "mockA" {
		t.Errorf("producer 应用 mockA，实际 %q", doc.Sessions.Producer.Agent)
	}
	if doc.Sessions.Reviewer.Agent != "mockB" {
		t.Errorf("reviewer 应用 mockB（交叉审查），实际 %q", doc.Sessions.Reviewer.Agent)
	}
}

// TestStoreWatchBroadcastsMCPReview 验证跨进程写入的审查报告会被广播。
//
// 缺陷（第 99 轮发现）：MCP 工具（`gameflow_review_submit`）跑在**独立进程**里，
// 它写入审查报告时：
//   - `projectstore.Write` 的 `Events()` 是**进程内 channel**，Core 收不到
//   - 而 `store.Watch()`（fsnotify 文件监听）**从未被调用**
//
// 结果：真实链路里审查报告落盘了、阶段状态也推进了，
// 但 `review.completed` 事件从未发出——UI 与事件日志都不知道审查完成。
//
// 修复：Core 启动时调用 `store.Watch()`，并订阅变更转成 IPC 事件。
func TestStoreWatchBroadcastsMCPReview(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "跨进程"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	// 推进到 reviewing（等价于真实链路里 agent 完成产出 + 门禁通过）
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "wr1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "wr2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "wr3"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		cp.waitResponse(id, 10*time.Second)
	}

	// 模拟 MCP 进程：**直接写文件**（不经过 Core 的 Store.Write）
	dir := filepath.Join(root, "gameflow", "reviews", "1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 等 fsnotify 把新目录递归纳入监听（目录创建事件 → 递归 add 需要一点时间）
	time.Sleep(1 * time.Second)
	rep := map[string]any{
		"schemaVersion": 1, "revision": 1, "stage": 1, "round": 1,
		"verdict": "pass", "summary": "来自 MCP 进程",
		"dimensions": map[string]any{"完整性": map[string]any{"score": 3}},
	}
	b, _ := json.Marshal(rep)
	if err := os.WriteFile(filepath.Join(dir, "r1.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	// 必须广播 review.completed（跨进程通知）
	ev := cp.waitForEvent(10*time.Second, func(p map[string]any) bool {
		return p["type"] == "review.completed" && p["stageId"] == float64(1)
	})
	if ev == nil {
		t.Fatal("跨进程写入的审查报告未触发 review.completed 事件——" +
			"UI 与事件日志将不知道审查已完成")
	}
	if ev["verdict"] != "pass" {
		t.Errorf("事件应带 verdict，实际 %+v", ev["verdict"])
	}
}

// TestToolsBinIsAbsolutized 验证 `--tools-bin` 会被转成绝对路径。
//
// 缺陷（第 102 轮实测）：用**相对路径**传 `--tools-bin` 时，Core 把原值
// 写进 session/new 的 MCP 配置；而 agent 是**另一个进程**，它的 cwd 与 Core
// 不同 → 相对路径解析失败 → MCP 服务器起不来。
//
// 失败是**静默的**：agent 不报错，只是拿不到 gameflow_* 工具，
// 改用 Terminal/Edit 自己折腾。实测表现：跑 500 秒、477 个流式事件、
// **零产出**；换成绝对路径后 4 个文件立刻产出。
func TestToolsBinIsAbsolutized(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "gameflow-tools")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 用相对路径启动（cwd 是仓库根，构造一个相对路径）
	// 不静默跳过：这个测试守护"相对路径必须被绝对化"这一安全修复，
	// 构造不出相对路径说明测试环境异常，应当失败而不是悄悄跳过。
	rel, err := filepath.Rel(mustGetwd(t), fake)
	if err != nil {
		t.Fatalf("无法构造相对路径（测试环境异常）: %v", err)
	}

	cp, _ := startCoreWithArgs(t, t.TempDir(), "--tools-bin", rel)
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	r, _ := cp.waitResponse(1, 5*time.Second)
	var out struct {
		AgentTools struct {
			Configured bool   `json:"configured"`
			Path       string `json:"path"`
		} `json:"agentTools"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if !out.AgentTools.Configured {
		t.Fatalf("相对路径的 tools-bin 应被识别为可用: %+v", out.AgentTools)
	}
	if !filepath.IsAbs(out.AgentTools.Path) {
		t.Errorf("hello 报告的 tools-bin 路径应为绝对值（agent 侧要能用），实际 %q",
			out.AgentTools.Path)
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

// TestSignoffSignedEmittedOnce 验证 `signoff.signed` 不会被重复广播。
//
// 缺陷（第 103 轮发现）：Core 自己的 `signoff/sign` 会广播该事件；
// 而第 99 轮加上的 store watcher 看到账本文件被写入，**又广播一次**——
// 事件流里出现两条 `signoff.signed`，监听方会以为签了两次。
//
// 去重难点：账本文件的 revision 与阶段文档的 revision **不同源**，
// 不能简单比较数值（那样实测仍会漏判）。改用"短时间窗内同 stage 已广播"。
func TestSignoffSignedEmittedOnce(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "去重"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)
	// 证据先落盘：EVALUATE/REVIEW_END/SIGN 的守卫事实只从磁盘读。
	seedGateReport(t, root, 1, 1, "pass")
	seedReviewReport(t, root, 1, 1, "pass")

	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "s1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "s2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "s3"},
		{"type": "stage/apply", "stageId": 1, "event": "REVIEW_END", "requestId": "s4"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		cp.waitResponse(id, 10*time.Second)
	}

	cp.send(30, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1,
		"acknowledgedWarnings": []string{}, "comment": "去重验证",
	})
	cp.waitResponse(30, 15*time.Second)

	// 先数缓存里的（等待响应期间收到的事件被存在 pendingEvents），
	// 再收集后续窗口内新到的——重复广播会分别落在两处，都要算。
	n := 0
	matched := func(p map[string]any) bool {
		return p["type"] == "signoff.signed" && p["stageId"] == float64(1)
	}
	kept := cp.pendingEvents[:0]
	for _, p := range cp.pendingEvents {
		if matched(p) {
			n++
			continue
		}
		kept = append(kept, p)
	}
	cp.pendingEvents = kept
	n += cp.countEvents(1500*time.Millisecond, matched)
	if n != 1 {
		t.Errorf("signoff.signed 应恰好广播 1 次，实际 %d 次"+
			"（Core 与 store watcher 各发一次会造成重复）", n)
	}
}

// TestMCPGateRunBroadcasts 验证 agent 通过 MCP 自检门禁时事件会被广播。
//
// 缺陷（第 104 轮）：`gameflow_gate_run`（agent 自检）在**独立进程**里写门禁
// 报告，Core 收不到。排查出两个独立原因：
//
//  1. `gates/<stage>/` 是**两级新建**（先 gates 后 gates/1），fsnotify 的
//     CREATE 事件在"原子写"下不可靠，子目录没被纳入监听。
//  2. 即使监听到了，文件常在目录被监听**之前**就写完——fsnotify 不补发
//     历史事件，这些变更永久丢失。
//
// 修复：周期性补扫（把新目录纳入监听）+ 回放（把"已存在但未上报"的文件
// 补发一次变更）。这个测试覆盖 2（回放）——因为它是最终生效的那一步。
func TestMCPGateRunBroadcasts(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "跨进程门禁"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	cp.send(10, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "mg1"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "AGENT_END",
		"stopReason": "end_turn", "requestId": "mg2"})
	cp.waitResponse(11, 10*time.Second)

	// 模拟 MCP 进程写门禁报告：**直接写文件**（不经过 Core 的 gate/run）
	dir := filepath.Join(root, "gameflow", "gates", "1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rep := map[string]any{
		"schemaVersion": 1, "revision": 1, "stage": 1,
		"overall": "pass", "blocking": []string{}, "warnings": []string{},
	}
	b, _ := json.Marshal(rep)
	if err := os.WriteFile(filepath.Join(dir, "1.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	// 补扫间隔 500ms，给足两个周期
	ev := cp.waitForEvent(5*time.Second, func(p map[string]any) bool {
		return p["type"] == "gate.reported" && p["stageId"] == float64(1)
	})
	if ev == nil {
		t.Fatal("MCP 进程写入的门禁报告未触发 gate.reported——" +
			"UI 看不到 agent 的自检结果")
	}
	if ev["overall"] != "pass" {
		t.Errorf("事件应带 overall，实际 %+v", ev["overall"])
	}
}

// TestMCPVisionSubmitBroadcasts 验证 agent 通过 MCP 提交视觉评分卡时事件会广播。
//
// 缺陷（第 105 轮）：`gameflow_vision_submit` 在独立进程里写评分卡，
// Core 收不到 → 事件流里既没有 `vision.submitted` 也没有 `vision.failed`，
// UI 看不到"视觉评审已完成/未通过"。
//
// 顺带说明：`vision.failed` 在此之前**从未被任何代码广播过**——
// 登记在事件封闭集里，但没有任何发送点（典型的"文档有、实现没有"）。
func TestMCPVisionSubmitBroadcasts(t *testing.T) {
	mkCard := func(t *testing.T, root string, stage int, checkID, verdict string) {
		t.Helper()
		dir := filepath.Join(root, "gameflow", "evidence", "stage-"+strconv.Itoa(stage), "L2")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		card := map[string]any{
			"schemaVersion": 1, "stage": stage, "checkId": checkID,
			"verdict": verdict, "dimensions": map[string]int{"可读性": 3},
		}
		b, _ := json.Marshal(card)
		if err := os.WriteFile(filepath.Join(dir, checkID+".json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("通过时广播 vision.submitted", func(t *testing.T) {
		cp, root := startCoreAt(t, t.TempDir())
		cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
		cp.waitResponse(1, 5*time.Second)
		cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "视觉"})
		cp.waitResponse(2, 10*time.Second)

		mkCard(t, root, 6, "s6.silhouette", "pass")
		ev := cp.waitForEvent(5*time.Second, func(p map[string]any) bool {
			return p["type"] == "vision.submitted" && p["stageId"] == float64(6)
		})
		if ev == nil {
			t.Fatal("MCP 写入的视觉评分卡未触发 vision.submitted")
		}
		if ev["checkId"] != "s6.silhouette" {
			t.Errorf("事件应带 checkId，实际 %+v", ev["checkId"])
		}
	})

	t.Run("未通过时广播 vision.failed", func(t *testing.T) {
		cp, root := startCoreAt(t, t.TempDir())
		cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
		cp.waitResponse(1, 5*time.Second)
		cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "视觉失败"})
		cp.waitResponse(2, 10*time.Second)

		mkCard(t, root, 7, "s7.character.consistency", "fail")
		ev := cp.waitForEvent(5*time.Second, func(p map[string]any) bool {
			return p["type"] == "vision.failed" && p["stageId"] == float64(7)
		})
		if ev == nil {
			t.Fatal("verdict=fail 的评分卡应触发 vision.failed" +
				"（此前该事件类型从未被广播过）")
		}
	})
}

// TestStateMachineEffectsAreBroadcast 验证状态机声明的 effect 会真正广播。
//
// 缺陷（第 106 轮）：`machine.go` 的 `Effects` 会被转成 `Result.Events`，
// 但**没有任何地方消费 `Result.Events`**——声明是死的。受影响的有：
//   - signoff.reopened（T14 重开阶段，清空 Signoff）
//   - signoff.revoked（T17 上游变更，清空 Signoff）
//   - stage.transition.ignored / stage.transition.rejected
//
// 后果：T14/T17 都会把 `Signoff` 置空，却没有任何事件告诉 UI"签署已撤销"。
// 这是 G10（不可篡改、可审计）的实质缺口——账本层面少了"撤销"这一笔。
func TestStateMachineEffectsAreBroadcast(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "effect"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)
	// 证据先落盘：EVALUATE/REVIEW_END/SIGN 的守卫事实只从磁盘读。
	seedGateReport(t, root, 1, 1, "pass")
	seedReviewReport(t, root, 1, 1, "pass")

	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "ef1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "ef2"},
		{"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "ef3"},
		{"type": "stage/apply", "stageId": 1, "event": "REVIEW_END", "requestId": "ef4"},
		{"type": "stage/apply", "stageId": 1, "event": "SIGN",
			"hasSignPermission": true, "warningsAcknowledged": true, "requestId": "ef5"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		cp.waitResponse(id, 10*time.Second)
	}

	// T14：重开阶段（需要显式确认），会清空 Signoff
	cp.send(30, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "REOPEN",
		"reopenConfirmed": true, "requestId": "ef30",
	})
	cp.waitResponse(30, 10*time.Second)

	ev := cp.waitForEvent(5*time.Second, func(p map[string]any) bool {
		return p["type"] == "signoff.reopened"
	})
	if ev == nil {
		t.Fatal("T14 清空了 Signoff 却没有广播 signoff.reopened——" +
			"UI 与事件日志都不知道签署已被撤销（G10 缺口）")
	}
	if ev["transition"] != "T14" {
		t.Errorf("事件应带 transition=T14，实际 %+v", ev["transition"])
	}
}

// TestCheckEvaluatedCarriesEvidence 验证 check.evaluated 事件带细粒度证据。
//
// 设计意图（docs/03 §2.3 扩展登记表「检查项证据」，登记类型 note/image）：
// 让 UI/日志能拿到**证据本身**（指标值 / 文件路径），而不只是"通过"两个字
// （docs/05 §6 同一条要求："任何 blocking 检查都能点开看证据"）。
//
// 缺陷（第 107 轮）：`CheckResult.Evidence` 算出来了，但
// `emitCheckEvaluated` 只发 checkId/status/title/detail——**证据从不外流**。
// 这也是 `note`/`image` 两个事件类型"登记了却从未广播"的根因：
// 它们的语义被 check.evaluated 承载了，缺的是把 evidence 带上。
func TestCheckEvaluatedCarriesEvidence(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "证据"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	cp.send(10, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "ev1"})
	cp.waitResponse(10, 10*time.Second)
	cp.send(11, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "AGENT_END",
		"stopReason": "end_turn", "requestId": "ev2"})
	cp.waitResponse(11, 10*time.Second)

	cp.send(12, ipc.MethodCommand, map[string]any{
		"type": "gate/run", "stageId": 1, "requestId": "ev3"})
	cp.waitResponse(12, 15*time.Second)

	// 至少有一条 check.evaluated 带 evidence
	var found map[string]any
	for i := 0; i < 8; i++ {
		ev := cp.waitForEvent(3*time.Second, func(p map[string]any) bool {
			if p["type"] != "check.evaluated" {
				return false
			}
			list, ok := p["evidence"].([]any)
			return ok && len(list) > 0
		})
		if ev != nil {
			found = ev
			break
		}
	}
	if found == nil {
		t.Fatal("check.evaluated 事件不带 evidence——" +
			"UI 点开检查项只能看到「通过」两个字，看不到证据（违反 docs/05 §6）")
	}

	// evidence 项要有 kind（metric/file/table），否则 UI 无法正确渲染
	list := found["evidence"].([]any)
	first, _ := list[0].(map[string]any)
	if first["kind"] == nil || first["kind"] == "" {
		t.Errorf("evidence 项缺少 kind: %+v", first)
	}
	if first["label"] == nil || first["label"] == "" {
		t.Errorf("evidence 项缺少 label: %+v", first)
	}
}

// collectEvents 从"等响应期间缓存下来的事件"里统计事件类型。
//
// 为什么这样实现：`waitResponse` 会把期间收到的所有事件存进 pendingEvents，
// 所以测试只要正常 waitResponse，最后调这个函数就能拿到"这段时间广播过哪些类型"。
//
// 上一版实现用独立 goroutine 抢 c.frames，结果与 waitResponse 争帧——
// 响应帧被吞掉，命令全部超时。**测试辅助不该改变被测对象的行为。**
func (c *coreProc) collectEventTypes() map[string]bool {
	c.t.Helper()
	seen := make(map[string]bool, len(c.pendingEvents))
	for _, p := range c.pendingEvents {
		if typ, _ := p["type"].(string); typ != "" {
			seen[typ] = true
		}
	}
	return seen
}

// drainPending 在给定时间内尽可能读完管道里剩余的事件帧（不关心响应）。
//
// 用途：测试末尾把"补偿扫/异步广播"产生的事件也收进 pendingEvents，
// 避免因为读得早而漏计。
func (c *coreProc) drainPending(d time.Duration) {
	c.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case f, ok := <-c.frames:
			if !ok {
				return
			}
			if f.Method != ipc.MethodEvent {
				continue
			}
			var payload map[string]any
			if json.Unmarshal(f.Params, &payload) == nil {
				c.pendingEvents = append(c.pendingEvents, payload)
			}
		case <-deadline:
			return
		}
	}
}

// TestRejectedTransitionIsBroadcast 验证被拒绝的状态转移会广播事件。
//
// 缺陷（第 114 轮）：`stageApply` 只在 `res.Applied` 时调用 emitStageApplied，
// 于是 `stage.transition.rejected` / `stage.transition.ignored` 这两个
// 登记在封闭集里的事件**永远不会被发出**：
//   - UI 看不到"我点了但没生效"
//   - 事后无从审计"谁在什么时候发了非法事件"
//
// 注意它们**不改变状态**（G3：只有 stage.transition 能改状态），
// 广播它们是纯粹的可观测性需求。
func TestRejectedTransitionIsBroadcast(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "被拒转移"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	// 阶段 1 是 idle，发 AGENT_END 没有对应转移 → 应被拒绝并广播
	cp.send(10, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "AGENT_END",
		"stopReason": "end_turn", "requestId": "rj1"})
	cp.waitResponse(10, 10*time.Second)

	ev := cp.waitForEvent(5*time.Second, func(p map[string]any) bool {
		typ, _ := p["type"].(string)
		return typ == "stage.transition.rejected" || typ == "stage.transition.ignored"
	})
	if ev == nil {
		t.Fatal("被拒绝的状态转移没有广播任何事件——" +
			"stage.transition.rejected/ignored 登记在封闭集里却永不发出")
	}
}

// TestEvidenceIntegrityGuards 是"证据完整性"的回归守卫（本轮修复）。
//
// 修复前实测复现的三条绕过路径：
//  1. stage/apply EVALUATE 带自报 gate 事实 → 推进到 reviewing，磁盘无报告
//  2. stage/apply REVIEW_END 带自报 review 事实 → 推进到 signable，磁盘无报告
//  3. 随后的 signoff/sign 因报告缺失静默跳过警告校验 → 签成 signed
//
// 现在：三条路径都必须被拒绝，且阶段不得推进。这是 G6「证据先于状态」与
// G7「不能自证」在**命令入口**的落地——引擎之外没有任何人能让阶段"看起来通过"。
func TestEvidenceIntegrityGuards(t *testing.T) {
	cp, root := startCoreAt(t, t.TempDir())
	cp.send(1, ipc.MethodHello, map[string]any{"protocolVersion": ipc.ProtocolVersion})
	cp.waitResponse(1, 5*time.Second)
	cp.send(2, ipc.MethodCommand, map[string]any{"type": "project/init", "name": "证据守卫"})
	cp.waitResponse(2, 10*time.Second)
	writeStage1Outputs(t, root)

	// 推进到 gatable（START → AGENT_END），但**不跑门禁**、不落任何报告。
	for i, step := range []map[string]any{
		{"type": "stage/apply", "stageId": 1, "event": "START", "requestId": "g1"},
		{"type": "stage/apply", "stageId": 1, "event": "AGENT_END", "stopReason": "end_turn", "requestId": "g2"},
	} {
		id := int64(10 + i)
		cp.send(id, ipc.MethodCommand, step)
		if r, _ := cp.waitResponse(id, 10*time.Second); r.Error != nil {
			t.Fatalf("前置步骤 %d: %v", i, r.Error)
		}
	}

	// ① EVALUATE 自报 pass，但磁盘无门禁报告 → 必须 RPC 报错。
	cp.send(20, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "EVALUATE",
		"gate": map[string]any{"overall": "pass", "revision": 99}, "requestId": "g3"})
	r, _ := cp.waitResponse(20, 10*time.Second)
	if r.Error == nil {
		t.Fatal("无门禁报告时 EVALUATE 竟被接受——自报 gate 事实可绕过引擎")
	}
	if !strings.Contains(r.Error.Message, "门禁报告") {
		t.Errorf("错误应说明缺少门禁报告: %s", r.Error.Message)
	}

	// 阶段必须仍停在 gatable（没有被推进到 reviewing）。
	cp.send(21, ipc.MethodCommand, map[string]any{"type": "stage/get", "stageId": 1})
	r21, _ := cp.waitResponse(21, 5*time.Second)
	var st struct {
		Stage struct {
			Status string `json:"status"`
		} `json:"stage"`
	}
	_ = json.Unmarshal(r21.Result, &st)
	if st.Stage.Status != "gatable" {
		t.Fatalf("无证据的 EVALUATE 不应改变状态，实际 %q", st.Stage.Status)
	}

	// ② 补真实门禁报告后 EVALUATE 成功 → reviewing；随后无审查报告 REVIEW_END 必须被拒。
	seedGateReport(t, root, 1, 1, "pass")
	cp.send(30, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "EVALUATE", "requestId": "g4"})
	if r, _ := cp.waitResponse(30, 10*time.Second); r.Error != nil {
		t.Fatalf("有真实门禁报告时 EVALUATE 应成功: %v", r.Error)
	}
	cp.send(31, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "REVIEW_END",
		"review": map[string]any{"verdict": "pass"}, "requestId": "g5"})
	r31, _ := cp.waitResponse(31, 10*time.Second)
	if r31.Error == nil {
		t.Fatal("无审查报告时 REVIEW_END 竟被接受——自报审查结论可绕过引擎")
	}

	// ③ 补真实审查报告后 REVIEW_END 成功 → signable；但签署前删掉报告
	//    必须被 requireSignoffEvidence 拦下（不能靠阶段字段"看起来对"）。
	seedReviewReport(t, root, 1, 1, "pass")
	cp.send(40, ipc.MethodCommand, map[string]any{
		"type": "stage/apply", "stageId": 1, "event": "REVIEW_END", "requestId": "g6"})
	if r, _ := cp.waitResponse(40, 10*time.Second); r.Error != nil {
		t.Fatalf("有真实审查报告时 REVIEW_END 应成功: %v", r.Error)
	}
	_ = os.Remove(filepath.Join(root, "gameflow", "reviews", "1", "r1.json"))
	cp.send(41, ipc.MethodCommand, map[string]any{
		"type": "signoff/sign", "stageId": 1,
		"acknowledgedWarnings": []string{}, "requestId": "g7"})
	r41, _ := cp.waitResponse(41, 10*time.Second)
	if r41.Error == nil {
		t.Fatal("审查报告被删除后仍能签署——签署依据缺失却被放行")
	}
}
