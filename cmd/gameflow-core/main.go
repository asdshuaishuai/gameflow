// gameflow-core 是独立的编排核心进程（docs/02 §2）。
//
// 它不依赖 Wails，可以无头运行、可以在 CI 里跑：
//
//	echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{...}}' | gameflow-core --project .
//
// 与桌面壳之间只有 stdio NDJSON（契约见 internal/ipc）。
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"gameflow/internal/vision"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gameflow/internal/acpclient"
	"gameflow/internal/canvas"
	"gameflow/internal/contract"
	"gameflow/internal/director"
	"gameflow/internal/engine"
	"gameflow/internal/eventlog"
	"gameflow/internal/gate"
	"gameflow/internal/impact"
	"gameflow/internal/ipc"
	"gameflow/internal/mcpserver"
	"gameflow/internal/project"
	"gameflow/internal/projectstore"
	"gameflow/internal/review"
	"gameflow/internal/signoff"
	"gameflow/internal/version"
	"gameflow/internal/workflow"
)

func main() {
	var project string
	var toolsBin string
	var policy string
	flag.StringVar(&project, "project", ".", "项目根目录")
	flag.StringVar(&policy, "permission-policy", "ask",
		"无交互时的权限策略：ask（默认，问人/拒绝）| allow_readonly（只读工具）| allow_contract（只读 + gameflow_* 契约工具，推荐）| allow_all（仅测试）")
	showVersion := flag.Bool("version", false, "打印版本与构建信息后退出")
	dumpContract := flag.String("dump-contract", "",
		"导出命令契约后退出：json | md | ts（供外部集成方校验/前端生成类型）")
	flag.StringVar(&toolsBin, "tools-bin", "",
		"gameflow-tools 可执行文件路径；指定后会作为 MCP 服务器交给 agent（docs/02 §3.5）")
	flag.Parse()

	if *showVersion {
		fmt.Println("gameflow-core", version.Get().String())
		return
	}
	if *dumpContract != "" {
		bundle := contract.Build(ipc.ProtocolVersion, ipc.RegisteredTypes())
		switch *dumpContract {
		case "json":
			b, err := bundle.JSON()
			if err != nil {
				fmt.Fprintln(os.Stderr, "gameflow-core:", err)
				os.Exit(1)
			}
			fmt.Println(string(b))
		case "md":
			fmt.Print(bundle.Markdown())
		case "ts":
			fmt.Print(contract.GenerateTS(bundle))
		default:
			fmt.Fprintf(os.Stderr, "gameflow-core: --dump-contract 只支持 json 或 md，收到 %q\n", *dumpContract)
			os.Exit(2)
		}
		return
	}

	if err := run(project, toolsBin, policy); err != nil {
		fmt.Fprintln(os.Stderr, "gameflow-core:", err)
		os.Exit(1)
	}
}

func init() {
	// 把 AGENTS.md 契约注入 project 包（避免 project → mcpserver 的循环依赖）。
	// agent 启动时读它，所以内容必须与真实工具集一致（有测试守护）。
	project.AgentsMDProvider = func() string { return mcpserver.AgentsMD }
}

func run(project, toolsBin, policy string) error {
	store, err := projectstore.Open(project)
	if err != nil {
		return fmt.Errorf("打开项目 %q: %w", project, err)
	}

	// tools-bin 必须转成**绝对路径**再交给 agent。
	//
	// 为什么：Core 会把 `--tools-bin` 的值写进 session/new 的 MCP 服务器配置，
	// agent 是**另一个进程**，它的 cwd 与 Core 不同——相对路径在那边解析失败，
	// MCP 服务器起不来。而失败是**静默的**：agent 不会报错，只是拿不到任何
	// gameflow_* 工具，于是用 Terminal/Edit 自己瞎折腾，表现为"很努力但不产出"。
	// 实测踩到过：用相对路径跑 500 秒零产出，换成绝对路径立刻正常。
	if toolsBin != "" {
		if abs, aerr := filepath.Abs(toolsBin); aerr == nil {
			toolsBin = abs
		}
	}

	c := &core{
		root:          store.Root(),
		toolsBin:      toolsBin,
		store:         store,
		agents:        make(map[string]acpclient.AgentHandle),
		disconnecting: make(map[string]bool),
		sessions:      make(map[string]*agentSession),
		perms:         newPermissionBroker(policy),
		stageLocks:    newStageLocks(),
	}
	srv := ipc.NewServer(os.Stdin, os.Stdout)
	c.srv = srv
	c.register()
	// 订阅 store 变更：MCP 工具跑在**独立进程**，它写入的审查报告
	// Core 无法直接感知——早期因此导致真实链路里 `review.completed`
	// 事件从未广播（UI 与事件日志都看不到审查完成）。
	// 注意：store.Events() 是**进程内** channel，跨进程无效——
	// tools 是独立进程，写它自己的 channel，Core 收不到。
	// 真正的跨进程通知只能靠**文件系统监听**（projectstore.Watch）。
	go func() {
		if werr := c.store.Watch(context.Background()); werr != nil {
			fmt.Fprintln(os.Stderr, "gameflow-core: 文件监听不可用（跨进程事件将缺失）:", werr)
		}
	}()
	go c.watchStoreChanges()

	// 装配事件日志（docs/06 §3.7）：G10 要求"所有门禁事件进事件日志"。
	// 没有它时，事后无法追溯"这个阶段当时为什么被判 pass"——
	// 阶段文档只有最终状态，内存事件流断开就丢。
	if el, eerr := eventlog.Open(c.root); eerr != nil {
		fmt.Fprintln(os.Stderr, "gameflow-core: 事件日志不可用（审计能力降级）:", eerr)
	} else {
		defer func() { _ = el.Close() }()
		srv.SetEventSink(func(seq int64, payload map[string]any) {
			typ, _ := payload["type"].(string)
			stage, _ := payload["stageId"].(int)
			e := eventlog.Entry{
				Seq: seq, Type: typ, Stage: stage,
			}
			switch typ {
			case "stage.transition":
				e.From = str(payload["from"])
				e.To = str(payload["to"])
				e.Transition = str(payload["transition"])
			}
			if a := str(payload["actor"]); a != "" {
				e.Actor = a
			}
			if !eventlog.ShouldLog(typ) {
				return
			}
			// 只保留诊断需要的字段，避免把整个载荷写进日志。
			e.Detail = pickDetail(payload)
			if aerr := el.Append(e); aerr != nil {
				// 旁路能力失败不影响主流程；写到 stderr 便于发现
				fmt.Fprintln(os.Stderr, "gameflow-core: 事件日志写入失败:", aerr)
			}
		})
	}
	defer c.shutdown()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Serve 在 stdin EOF（桌面壳关闭）时返回，这就是优雅退出信号。
	if err := srv.Serve(ctx); err != nil {
		return err
	}
	return nil
}

type core struct {
	srv   *ipc.Server
	root  string
	store *projectstore.Store

	mu     sync.Mutex
	agents map[string]acpclient.AgentHandle
	// disconnecting 标记"用户主动断开中"，用于区分主动 vs 意外退出。
	disconnecting map[string]bool
	revision      int64

	// toolsBin 是 gameflow-tools 可执行文件；非空时随 session/new 交给 agent。
	toolsBin string

	// lastAgentError 记录最近的 agent 回合错误（阶段无关，用于诊断）。
	// agent 额度耗尽/模型不可用在底层都表现为"回合出错"，
	// 保留原文才能让诊断归类（实测：额度耗尽被包装成 unrecognized_model）。
	lastAgentError string

	// engineID / engineVersion 是项目配置的引擎（阶段 9/10 用它选适配器）。
	engineID      string
	engineVersion string
	// 注意：视觉/引擎等开关**不缓存**在 core 结构体里。
	// project/init 可能在 core 启动之后才写配置，缓存会导致
	// "同一进程内配置不生效"（实测踩到过）。每次从 gameflow.yaml 读。
	_ struct{}

	// sessions 按"阶段 + 角色"索引（docs/03 §7.1：产出者与审查者必须分离）。
	sessions map[string]*agentSession
	// perms 是权限请求的等待表。
	perms *permissionBroker

	// stageLocks 按阶段分锁：同一阶段单写者，不同阶段可并行
	// （docs/03 §7.3 的并行组 {4,6} 与 {7,8,9}）。
	stageLocks *stageLocks
}

func (c *core) register() {
	c.srv.Handle(ipc.MethodHello, c.handleHello)
	c.srv.Handle(ipc.MethodStateGet, c.handleStateGet)
	c.srv.Handle(ipc.MethodCommand, c.handleCommand)
}

// —— 握手 ——

type helloParams struct {
	ProtocolVersion int    `json:"protocolVersion"`
	ProjectRoot     string `json:"projectRoot"`
}

type helloResult struct {
	ProtocolVersion int          `json:"protocolVersion"`
	CoreVersion     string       `json:"coreVersion"`
	Build           version.Info `json:"build"`
	ProjectRoot     string       `json:"projectRoot"`
	// AgentTools 是 agent 侧 MCP 工具的可用性（缺失时 UI 应显著提示）。
	AgentTools toolsStatus `json:"agentTools"`
	// Template 是模板冻结状态（docs/03 §8）：冻结后不得增删阶段。
	Template     map[string]any `json:"template"`
	Capabilities []string       `json:"capabilities"`
	Revision     int64          `json:"revision"`
}

func (c *core) handleHello(ctx context.Context, raw json.RawMessage) (any, error) {
	var p helloParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "hello 参数解析失败: " + err.Error()}
		}
	}
	if p.ProtocolVersion != 0 && p.ProtocolVersion != ipc.ProtocolVersion {
		return nil, &ipc.RPCError{
			Code:    ipc.CodeInvalidParams,
			Message: fmt.Sprintf("协议版本不一致：客户端 %d / core %d", p.ProtocolVersion, ipc.ProtocolVersion),
		}
	}
	return helloResult{
		ProtocolVersion: ipc.ProtocolVersion,
		CoreVersion:     version.Version,
		Build:           version.Get(),
		ProjectRoot:     c.root,
		// AgentTools 明确告知 agent 侧工具是否就绪。
		//
		// 为什么要暴露：漏传 --tools-bin 时，agent 依然能连上、能对话，
		// 但**拿不到任何 gameflow_* 编排工具**——它只能凭空写文件，
		// 无法自检门禁、无法提交结构化审查。界面上看不出异常，
		// 表现为"agent 很努力但阶段推不动"（实测踩到过）。
		AgentTools: c.toolsStatus(),
		Template:   c.templateStatus(),
		Capabilities: []string{
			"agent.connect", "agent.disconnect", "state.get",
			"stage.create", "stage.apply", "stage.get", "stage.list",
			"gate.run", "gate.get", "review.submit", "review.get", "signoff.sign", "signoff.get",
			"project.init", "review.request", "revise.request", "usage.summary", "vision.request", "vision.submit",
			"artifacts.animation", "artifacts.canvas", "artifacts.timeline",
			"stage.diagnose", "run.milestone", "session.recover", "session.status",
			"session.set_config", "config.set",
			"engine.list", "engine.scaffold", "engine.build", "engine.diagnostics",
			"impact.analyze", "session.open", "session.prompt", "session.cancel",
			"session.permission.respond",
		},
		Revision: c.currentRevision(),
	}, nil
}

// —— 状态 ——

type agentState struct {
	ID   string                      `json:"id"`
	Info acpclient.AgentInfo         `json:"info"`
	Caps acpclient.AgentCapabilities `json:"capabilities"`
}

type stateSnapshot struct {
	Revision    int64             `json:"revision"`
	ProjectRoot string            `json:"projectRoot"`
	Agents      []agentState      `json:"agents"`
	Stages      []*workflow.Stage `json:"stages"`
}

func (c *core) handleStateGet(ctx context.Context, raw json.RawMessage) (any, error) {
	return c.snapshot(), nil
}

func (c *core) snapshot() stateSnapshot {
	c.mu.Lock()
	agents := make([]agentState, 0, len(c.agents))
	for id, h := range c.agents {
		agents = append(agents, agentState{ID: id, Info: h.Info(), Caps: h.Caps()})
	}
	rev := c.revision
	c.mu.Unlock()

	return stateSnapshot{
		Revision:    rev,
		ProjectRoot: c.root,
		Agents:      agents,
		Stages:      loadAllStages(c.store),
	}
}

// loadAllStages 读取 1..10 中已存在的阶段文档。
func loadAllStages(s *projectstore.Store) []*workflow.Stage {
	out := make([]*workflow.Stage, 0, 10)
	for i := 1; i <= 10; i++ {
		st, err := workflow.Load(s, i)
		if err != nil {
			continue // 未创建的阶段跳过
		}
		out = append(out, st)
	}
	return out
}

func (c *core) currentRevision() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

func (c *core) bump() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revision++
	return c.revision
}

// —— 命令分发 ——

type commandParams struct {
	Type    string   `json:"type"`
	ID      string   `json:"id"`
	Command []string `json:"command"`
	Dir     string   `json:"dir"`
	Env     []string `json:"env"`

	// stage/*
	StageID   int    `json:"stageId"`
	Name      string `json:"name"`
	Event     string `json:"event"`
	RequestID string `json:"requestId"`
	Cause     string `json:"cause"`

	StopReason           string                `json:"stopReason"`
	Gate                 *workflow.GateFacts   `json:"gate"`
	Review               *workflow.ReviewFacts `json:"review"`
	HasSignPermission    bool                  `json:"hasSignPermission"`
	WarningsAcknowledged bool                  `json:"warningsAcknowledged"`
	NoGateAcknowledged   bool                  `json:"noGateAcknowledged"`
	ReopenConfirmed      bool                  `json:"reopenConfirmed"`
	UpstreamAffects      bool                  `json:"upstreamAffects"`
	MaxReviewRounds      int                   `json:"maxReviewRounds"`

	// vision/request, vision/submit
	CheckID    string           `json:"checkId"`
	Dimensions map[string]int   `json:"dimensions"`
	Anomalies  []vision.Anomaly `json:"anomalies"`
	Subject    string           `json:"subject"`
	By         string           `json:"by"`
	// artifacts/canvas
	BoardID string `json:"boardId"`
	// artifacts/timeline
	TimelineID string `json:"timelineId"`
	// config/set
	ConfigKey string `json:"configKey"`
	IntValue  int    `json:"intValue"`
	IntList   []int  `json:"intList"`

	// session/set-config（复用下面的 OptionID 字段，与权限应答同名同义）
	ValueID   string `json:"valueId"`
	BoolValue *bool  `json:"boolValue"`

	// run/milestone
	TargetStage    int     `json:"targetStage"`
	Mode           string  `json:"mode"`
	MaxStages      int     `json:"maxStages"`
	MaxDurationSec int     `json:"maxDurationSec"`
	MaxCostUSD     float64 `json:"maxCostUsd"`
	// engine/*
	engineID      string
	engineVersion string

	EngineID      string `json:"engineId"`
	EngineVersion string `json:"engineVersion"`
	Template      string `json:"template"`

	// session/*
	AgentID      string `json:"agentId"`
	Role         string `json:"role"`
	Text         string `json:"text"`
	OptionID     string `json:"optionId"`
	PermissionID int64  `json:"permissionId"`

	// impact/analyze
	ChangedFiles []string `json:"changedFiles"`

	// review/submit
	Report *review.Report `json:"report"`
	// signoff/sign
	AcknowledgedWarnings []string `json:"acknowledgedWarnings"`
	Comment              string   `json:"comment"`
}

func (c *core) handleCommand(ctx context.Context, raw json.RawMessage) (any, error) {
	var p commandParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "命令参数解析失败: " + err.Error()}
	}
	switch p.Type {
	case "agent/connect":
		return c.connectAgent(ctx, p)
	case "agent/disconnect":
		return c.disconnectAgent(ctx, p)
	case "ping":
		return map[string]any{"pong": true}, nil
	case "project/init":
		return c.projectInit(ctx, p)
	case "stage/create":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.stageCreate(ctx, p)
	case "stage/apply":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.stageApply(ctx, p)
	case "usage/summary":
		return c.usageSummary(ctx, p)
	case "engine/list":
		return c.engineList(ctx, p)
	case "engine/scaffold":
		return c.engineScaffold(ctx, p)
	case "engine/build":
		return c.engineBuild(ctx, p)
	case "engine/diagnostics":
		return c.engineDiagnostics(ctx, p)
	case "artifacts/timeline":
		return c.timelineArtifact(ctx, p)
	case "artifacts/canvas":
		return c.canvasArtifact(ctx, p)
	case "artifacts/animation":
		return c.animationArtifact(ctx, p)
	case "stage/get":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.stageGet(ctx, p)
	case "gate/run":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.gateRun(ctx, p)
	case "run/milestone":
		return c.runMilestone(ctx, p)
	case "stage/diagnose":
		return c.stageDiagnose(ctx, p)
	case "stage/diagnose/all":
		return c.stageDiagnoseAll(ctx)
	case "gate/get":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.gateGet(ctx, p)
	case "review/submit":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.reviewSubmit(ctx, p)
	case "review/get":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.reviewGet(ctx, p)
	case "signoff/sign":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.signoffSign(ctx, p)
	case "revise/request":
		return c.reviseRequest(ctx, p)
	case "vision/request":
		return c.visionRequest(ctx, p)
	case "vision/submit":
		return c.visionSubmitHuman(ctx, p)
	case "review/request":
		return c.reviewRequest(ctx, p)
	case "signoff/get":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.signoffGet(ctx, p)
	case "impact/analyze":
		unlock := c.stageLocks.Lock(p.StageID)
		defer unlock()
		return c.impactAnalyze(ctx, p)
	case "session/open":
		return c.sessionOpen(ctx, p)
	case "session/prompt":
		return c.sessionPrompt(ctx, p)
	case "session/cancel":
		return c.sessionCancel(ctx, p)
	case "config/set":
		return c.configSet(ctx, p)
	case "session/set-config":
		return c.sessionSetConfig(ctx, p)
	case "session/recover":
		return c.sessionRecover(ctx, p)
	case "session/status":
		return c.sessionStatus(ctx)
	case "session/permission/respond":
		return c.permissionRespond(ctx, p)
	default:
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "未知命令类型: " + p.Type}
	}
}

// —— agent 命令 ——

func (c *core) connectAgent(ctx context.Context, p commandParams) (any, error) {
	if p.ID == "" {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "缺少 agent id"}
	}
	if len(p.Command) == 0 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "缺少 agent 启动命令"}
	}

	agentID := p.ID
	h, err := acpclient.NewAgent(ctx, acpclient.Config{
		ID:      agentID,
		Command: p.Command,
		Dir:     p.Dir,
		Env:     p.Env,
		Stderr:  os.Stderr,
		PermissionHandler: func(hctx context.Context, req acpclient.PermissionRequest) (acpclient.PermissionDecision, error) {
			return c.handlePermission(hctx, agentID, req)
		},
	})
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "连接 agent 失败: " + err.Error()}
	}

	c.mu.Lock()
	if old, ok := c.agents[p.ID]; ok {
		delete(c.agents, p.ID)
		_ = old.Close(context.Background())
	}
	c.agents[p.ID] = h
	c.mu.Unlock()

	rev := c.bump()
	st := agentState{ID: p.ID, Info: h.Info(), Caps: h.Caps()}
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "agent.connected", "revision": rev, "agent": st,
	})

	// 监听 agent 进程退出——**意外死亡必须被看见**。
	//
	// 缺失时的表现：agent 崩溃（模型 429、进程被 OOM 杀、npx 失败）与
	// "agent 正在忙"完全无法区分，阶段永远停在 running，
	// 用户看到"很努力但推不动"，只能自己猜（实测踩到过多次）。
	go c.watchAgentExit(p.ID, h)

	return map[string]any{"agent": st, "revision": rev}, nil
}

// watchAgentExit 在 agent 进程意外退出时清理状态并广播事件。
//
// 主动 disconnect 也走同一路径，因此两者对 UI 的表现一致——
// 但事件里区分了 `expected`，便于诊断"是我关的还是它自己崩的"。
func (c *core) watchAgentExit(agentID string, h acpclient.AgentHandle) {
	<-h.Done()

	c.mu.Lock()
	cur, ok := c.agents[agentID]
	// 只有当映射里仍是这个 handle 时才清理（可能已被重连替换）
	if !ok || cur != h {
		c.mu.Unlock()
		return
	}
	delete(c.agents, agentID)
	expected := c.disconnecting[agentID]
	delete(c.disconnecting, agentID)
	c.mu.Unlock()

	rev := c.bump()
	payload := map[string]any{
		"type": "agent.disconnected", "revision": rev, "agentId": agentID,
		"expected": expected,
	}
	if !expected {
		payload["reason"] = "agent 进程意外退出（连接已关闭）"
	}
	_ = c.srv.Notify(ipc.MethodEvent, payload)
}

func (c *core) disconnectAgent(ctx context.Context, p commandParams) (any, error) {
	c.mu.Lock()
	h, ok := c.agents[p.ID]
	if ok {
		// 标记"主动断开"：watchAgentExit 据此区分主动 vs 意外退出。
		c.disconnecting[p.ID] = true
		delete(c.agents, p.ID)
	}
	c.mu.Unlock()
	if !ok {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "未知 agent: " + p.ID}
	}

	// Close 报错（常见于进程已被信号杀掉 / 上下文取消）**不阻断事件广播**：
	// agent 已经不可用了，UI 必须知道；否则会出现"agent 没了但界面还显示已连接"。
	closeErr := h.Close(context.Background())

	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "agent.disconnected", "revision": rev, "agentId": p.ID,
		"expected": true,
	})
	out := map[string]any{"ok": true, "revision": rev}
	if closeErr != nil {
		out["closeError"] = closeErr.Error() // 如实报告，但不阻止断开完成
	}
	return out, nil
}

// —— stage 命令 ——

func (c *core) stageCreate(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	// 模板冻结后不允许增删阶段（docs/03 §8）。
	// 阶段集合只能在新建项目时通过 stageTemplate 预声明——
	// 运行中加阶段会让验收链变成"边做边改"，历史无法解释。
	var existing []*workflow.Stage
	for s := 1; s <= 10; s++ {
		if doc, lerr := workflow.Load(c.store, s); lerr == nil {
			existing = append(existing, doc)
		}
	}
	if verr := project.ValidateStageSetChange(existing, true); verr != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: verr.Error()}
	}

	st := workflow.NewStage(p.StageID, p.Name)
	out, err := workflow.Save(ctx, c.store, st, requestIDOr(p.RequestID), nil)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "创建阶段失败: " + err.Error()}
	}
	if out.Status != projectstore.StatusOK {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "创建阶段失败: " + string(out.Status)}
	}
	c.emitStageChanged(out.Doc, "")
	return map[string]any{"stage": out.Doc, "revision": c.currentRevision()}, nil
}

func (c *core) stageApply(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	ev := workflow.Event(p.Event)
	in := workflow.Input{
		StopReason:           p.StopReason,
		HasSignPermission:    p.HasSignPermission,
		WarningsAcknowledged: p.WarningsAcknowledged,
		NoGateAcknowledged:   p.NoGateAcknowledged,
		ReopenConfirmed:      p.ReopenConfirmed,
		UpstreamAffects:      p.UpstreamAffects,
		// 审查轮次上限由项目配置决定，不接受调用方自报（否则等于绕过 rounds 语义）。
		MaxReviewRounds: c.projectConfig().Limits.MaxReviewRounds,
		Cause:           p.Cause,
	}

	// —— 证据完整性：EVALUATE / REVIEW_END 的守卫事实必须来自磁盘 ——
	//
	// docs/03 §3.6 G6「证据落盘先于状态推进」+ G7「不能自证」。
	// 早期这里直接采用调用方在载荷里自报的 `gate` / `review` 事实：
	// 于是 `stage/apply EVALUATE {"overall":"pass"}` 可以把阶段推进到 reviewing，
	// 而磁盘上**根本不存在**那份门禁报告；REVIEW_END 同理，可把一个从未落盘的
	// 审查结论当作通过，随后 `signoff/sign` 读不到报告又静默跳过警告校验——
	// 整条"证据 → 状态 → 签署"链被击穿（实测复现）。
	//
	// 正确的不变式：事实只能由引擎产出（`gate/run` 落盘、审查者提交报告落盘），
	// 命令入口只负责**读取**它们，绝不信任调用方传入的结论。
	//
	// 只在阶段处于该事件**适用状态**时派生：其它状态下应由状态机守卫返回
	// "非法转移"这一业务结果（rejected），而不是这里抛 RPC 错误——
	// 否则 `stage/apply` 对非法状态的语义就从"被拒绝"变成了"报错"。
	curStatus := workflow.Status("")
	if st, lerr := workflow.Load(c.store, p.StageID); lerr == nil {
		curStatus = st.Status
	}
	switch ev {
	case workflow.EvEvaluate:
		if curStatus == workflow.StatusGatable {
			gf, gerr := c.latestGateFacts(p.StageID)
			if gerr != nil {
				return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: gerr.Error()}
			}
			in.Gate = gf
		}
	case workflow.EvReviewEnd:
		if curStatus == workflow.StatusReviewing {
			rf, rerr := c.latestReviewFacts(p.StageID)
			if rerr != nil {
				return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: rerr.Error()}
			}
			in.Review = rf
		}
	case workflow.EvSign:
		// 签署前必须能读到门禁与审查报告：缺失即拒绝，而不是靠状态字段"看起来对"。
		if curStatus == workflow.StatusSignable {
			if derr := c.requireSignoffEvidence(p.StageID); derr != nil {
				return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: derr.Error()}
			}
		}
	}

	// 启动类事件要过依赖门岗（T1/T2）；其它事件由状态机守卫负责。
	if ev == workflow.EvStart {
		if derr := c.requireDeps(p.StageID); derr != nil {
			return nil, derr
		}
	}
	// 签署必须带基线指纹：signedAt/baselineHash 是影响分析的依据。
	// 让 stage/apply SIGN 与 signoff/sign 完全等价，避免"能签但基线是空"。
	if ev == workflow.EvSign && in.BaselineHash == "" {
		b, berr := baselineHash(c.root)
		if berr != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInternalError,
				Message: "计算基线指纹失败: " + berr.Error()}
		}
		in.BaselineHash = b
	}

	res, saved, err := workflow.ApplyAndSave(ctx, c.store, p.StageID, ev, in, requestIDOr(p.RequestID))
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "应用事件失败: " + err.Error()}
	}
	// 签署必须留下完整记录——无论从哪条命令进来。
	// 早期只有 signoff/sign 会算 baseline、写账本、存 content-addressed 基线；
	// stage/apply SIGN 三者全跳过了（实测踩到：阶段 signed 但 signoffs/ 为空、
	// signedAt 与 baselineHash 都是空）。所有签署路径必须等价。
	if ev == workflow.EvSign && res.Applied {
		if lerr := c.finalizeSignoff(ctx, saved); lerr != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInternalError,
				Message: "签署已生效但收尾失败: " + lerr.Error()}
		}
	}
	if res.Applied && saved != nil {
		c.emitStageApplied(saved, res)
	} else if saved != nil {
		// **被拒绝 / 被忽略**的转移也要留痕。
		//
		// 缺陷（第 114 轮）：此前只在 `res.Applied` 时广播，于是
		// `stage.transition.rejected` / `stage.transition.ignored` 两个
		// 登记在封闭集里的事件**永远不会被发出**——UI 看不到"我点了但没生效"，
		// 事后也无从审计"谁在什么时候发了非法事件"。
		//
		// 注意它们**不改变状态**（G3：只有 stage.transition 能改状态），
		// 所以这里只是通知，不触发快照里的状态变化。
		for _, e := range res.Events {
			if !ipc.IsRegistered(e.Type) {
				continue
			}
			rev := c.bump()
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": e.Type, "revision": rev, "stageId": saved.ID,
				"from": e.From, "event": string(e.Event), "reason": e.Reason,
			})
		}
	}
	return map[string]any{
		"result": res,
		"stage":  saved,
	}, nil
}

// latestGateFacts 从磁盘读取该阶段**最新一次真实求值**的门禁结论。
//
// 这是 `stage/apply EVALUATE` 的唯一事实来源。没有门禁报告就明确报错，
// 绝不接受调用方自报的 overall（那样等于让人手动"宣布"门禁通过）。
func (c *core) latestGateFacts(stageID int) (*workflow.GateFacts, error) {
	rep, err := gate.Latest(c.store, stageID)
	if err != nil {
		return nil, fmt.Errorf("阶段 %d 还没有门禁报告，不能 EVALUATE（先 gate/run 或让 agent 自检）: %w",
			stageID, err)
	}
	return &workflow.GateFacts{
		Overall:  rep.Overall,
		Revision: rep.GateRevision,
		Path:     gate.RelPath(stageID, rep.GateRevision),
	}, nil
}

// latestReviewFacts 从磁盘读取该阶段**本轮真实提交**的审查报告结论。
//
// round 由引擎决定（阶段已完成轮次 + 1），与 review/submit、MCP ReviewSubmit
// 落盘时一致；读不到报告即拒绝，不信任载荷里的 verdict。
func (c *core) latestReviewFacts(stageID int) (*workflow.ReviewFacts, error) {
	st, err := workflow.Load(c.store, stageID)
	if err != nil {
		return nil, err
	}
	round := st.Rounds.Review + 1
	rep, rerr := projectstore.ReadDoc[*review.Report](c.store, review.DocID(stageID, round))
	if rerr != nil {
		return nil, fmt.Errorf("阶段 %d 第 %d 轮还没有审查报告，不能 REVIEW_END（先 review/submit 或让审查者提交）: %w",
			stageID, round, rerr)
	}
	return &workflow.ReviewFacts{
		Verdict: rep.Verdict,
		Path:    review.RelPath(stageID, round),
	}, nil
}

// requireSignoffEvidence 在签署前确认门禁与审查证据确实在磁盘上。
//
// 签署绑定的是"这份证据"，所以证据缺失时不能只凭阶段文档里的
// currentGate/currentReview 指针放行——那些字段可能来自历史伪造路径。
// 同时把报告里的 warnings 逐条带出，供上层做"逐条确认"的比对。
func (c *core) requireSignoffEvidence(stageID int) error {
	st, err := workflow.Load(c.store, stageID)
	if err != nil {
		return err
	}
	if st.CurrentGate == nil {
		return fmt.Errorf("阶段 %d 没有门禁结论，不能签署", stageID)
	}
	if _, gerr := projectstore.ReadDoc[*gate.Report](c.store,
		gate.DocID(stageID, st.CurrentGate.Revision)); gerr != nil {
		return fmt.Errorf("阶段 %d 的门禁报告 gates/%d/%d.json 不存在，签署依据缺失: %w",
			stageID, stageID, st.CurrentGate.Revision, gerr)
	}
	if st.Rounds.Review == 0 {
		return fmt.Errorf("阶段 %d 还没有完成过任何审查轮次，不能签署", stageID)
	}
	if _, rerr := projectstore.ReadDoc[*review.Report](c.store,
		review.DocID(stageID, st.Rounds.Review)); rerr != nil {
		return fmt.Errorf("阶段 %d 的审查报告 reviews/%d/r%d.json 不存在，签署依据缺失: %w",
			stageID, stageID, st.Rounds.Review, rerr)
	}
	return nil
}

func (c *core) stageGet(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	st, err := workflow.Load(c.store, p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}
	return map[string]any{"stage": st}, nil
}

// —— 审查与签署命令 ——

// maxReviewRounds 返回项目的审查轮次上限（来自 gameflow.yaml，缺省 3）。
//
// 早期这里是 `const maxReviewRounds = 3`，于是 `config/set maxReviewRounds`
// 写进 yaml 的值只有 run/milestone 与 diagnose 读——用户改了配置，审查入口
// 仍按 3 轮升级人工，表现为"配置看起来生效，换条路径就失效"。
func (c *core) maxReviewRounds() int {
	if n := c.projectConfig().Limits.MaxReviewRounds; n > 0 {
		return n
	}
	return 3
}

// reviewSubmit 校验并落盘结构化审查报告，然后驱动 REVIEW_END（T9/T10/T11）。
//
// 轮次由引擎决定（阶段已完成轮次 + 1），不接受 agent 自报；verdict 也由引擎
// 重新计算（docs/03 §4.3），agent 自报不一致会被拒绝。
func (c *core) reviewSubmit(ctx context.Context, p commandParams) (any, error) {
	if p.Report == nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "缺少 report"}
	}
	st, err := workflow.Load(c.store, p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}
	if st.Status != workflow.StatusReviewing {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "当前状态是 " + string(st.Status) + "，只有 reviewing 才能提交审查报告"}
	}

	round := st.Rounds.Review + 1
	rep := p.Report
	rep.Stage = p.StageID
	rep.Round = round
	if err := review.Validate(rep, p.StageID, round); err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "审查报告非法: " + err.Error()}
	}
	out, err := review.Save(ctx, c.store, rep, requestIDOr(p.RequestID))
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "保存审查报告失败: " + err.Error()}
	}
	if out.Status != projectstore.StatusOK {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "保存审查报告失败: " + string(out.Status)}
	}

	in := workflow.Input{
		Review:          &workflow.ReviewFacts{Verdict: rep.Verdict, Path: review.RelPath(p.StageID, round)},
		MaxReviewRounds: c.maxReviewRounds(),
	}
	res, saved, err := workflow.ApplyAndSave(ctx, c.store, p.StageID, workflow.EvReviewEnd, in, requestIDOr(""))
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "驱动 REVIEW_END 失败: " + err.Error()}
	}

	// 登记"Core 已广播"，让 store watcher 跳过同一条（避免重复事件）。
	if cur, lerr := workflow.Load(c.store, p.StageID); lerr == nil {
		selfEmitted.Store(p.StageID, cur.RevisionValue)
	}
	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "review.completed", "revision": rev, "stageId": p.StageID,
		"round": round, "verdict": rep.Verdict, "transition": res.Transition,
		"escalated": res.Transition == "T11", "source": "core",
	})
	if saved != nil {
		c.emitStageApplied(saved, res)
	}

	// T10：审查 FAIL 且还有轮次 → 自动带意见回灌产出者，形成返工闭环。
	// T11：轮次耗尽 → 停在 halted+needsHuman，由人决定（不自动返工）。
	revised := false
	if res.Transition == "T10" {
		if ferr := c.feedBackToProducer(context.Background(), p.StageID, round, p.AgentID); ferr != nil {
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "revise.failed", "stageId": p.StageID, "round": round, "message": ferr.Error(),
			})
		} else {
			revised = true
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": "revise.sent", "stageId": p.StageID, "round": round, "auto": true,
			})
		}
	}
	return map[string]any{
		"report": out.Doc, "result": res, "stage": saved, "autoRevise": revised,
	}, nil
}

// reviewGet 返回某阶段最近一轮审查报告（供证据卡展示维度与意见）。
func (c *core) reviewGet(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	st, err := workflow.Load(c.store, p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}
	if st.Rounds.Review == 0 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "该阶段还没有审查报告"}
	}
	rep, rerr := projectstore.ReadDoc[*review.Report](c.store, review.DocID(p.StageID, st.Rounds.Review))
	if rerr != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "读取审查报告失败: " + rerr.Error()}
	}
	return map[string]any{"report": rep}, nil
}

// signoffSign 执行人工签署（T12）并写入 append-only 签署账本。
func (c *core) signoffSign(ctx context.Context, p commandParams) (any, error) {
	st, err := workflow.Load(c.store, p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "阶段不存在: " + err.Error()}
	}
	if st.Status != workflow.StatusSignable {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "当前状态是 " + string(st.Status) + "，只有 signable 才能签署"}
	}

	// 签署依据必须在磁盘上：门禁报告 + 审查报告缺一不可。
	//
	// 早期警告校验写成 `if rerr == nil { ... }`——报告缺失时**静默跳过**，
	// 于是"阶段字段显示审核通过但盘上没有任何报告"也能签成。那等于把
	// G6「证据先于状态」和 G7「不能自证」一起击穿（实测复现）。
	if derr := c.requireSignoffEvidence(p.StageID); derr != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: derr.Error()}
	}

	// 警告必须逐条确认（canSign 条件之一）：以最近一次审查报告为准。
	acked := map[string]bool{}
	for _, w := range p.AcknowledgedWarnings {
		acked[w] = true
	}
	if latestReview, rerr := projectstore.ReadDoc[*review.Report](c.store,
		review.DocID(p.StageID, st.Rounds.Review)); rerr == nil {
		var missing []string
		for _, w := range latestReview.Warnings {
			if !acked[w] {
				missing = append(missing, w)
			}
		}
		if len(missing) > 0 {
			return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
				Message: "以下审查警告尚未确认: " + joinStrings(missing, "；")}
		}
	}

	baseline, err := baselineHash(c.root)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "计算基线指纹失败: " + err.Error()}
	}

	in := workflow.Input{
		HasSignPermission:    true,
		WarningsAcknowledged: true,
		BaselineHash:         baseline,
	}
	res, saved, err := workflow.ApplyAndSave(ctx, c.store, p.StageID, workflow.EvSign, in, requestIDOr(""))
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "签署失败: " + err.Error()}
	}
	if !res.Applied {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "签署被拒绝: " + res.Reason}
	}

	gateRev := int64(0)
	if saved != nil && saved.CurrentGate != nil {
		gateRev = saved.CurrentGate.Revision
	}
	ledger := signoff.Open(c.root)
	rec, err := ledger.Append(p.StageID, signoff.Record{
		Type:                 signoff.TypeSigned,
		By:                   "user:local",
		GateRevision:         gateRev,
		BaselineHash:         baseline,
		AcknowledgedWarnings: p.AcknowledgedWarnings,
		Comment:              p.Comment,
	})
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "写签署账本失败: " + err.Error()}
	}

	// 记录内容寻址基线：后续影响分析以它为"签署时的产出指纹"（docs/03 §5.4）。
	if berr := c.saveBaseline(ctx, p.StageID, gateRev); berr != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "写基线失败: " + berr.Error()}
	}

	// 登记"Core 刚广播过"，让 store watcher 在短窗口内跳过（避免重复事件）。
	selfEmittedSignoff.Store(p.StageID, time.Now())
	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "signoff.signed", "revision": rev, "stageId": p.StageID,
		"gateRevision": gateRev, "baselineHash": baseline, "transition": res.Transition,
		"source": "core",
	})
	c.emitStageApplied(saved, res)
	return map[string]any{"stage": saved, "result": res, "signoff": rec}, nil
}

// signoffGet 返回某阶段的签署账本与"当前是否有效"。
func (c *core) signoffGet(ctx context.Context, p commandParams) (any, error) {
	ledger := signoff.Open(c.root)
	records, err := ledger.Read(p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "读取账本失败: " + err.Error()}
	}
	signed, last, err := ledger.Effective(p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "回放账本失败: " + err.Error()}
	}

	// 待签署请求：agent 可能主动请求过签署（gameflow_signoff_request）。
	var pending *signoff.Request
	if st, serr := workflow.Load(c.store, p.StageID); serr == nil && st.CurrentGate != nil {
		pending = signoff.PendingRequest(c.root, p.StageID, st.CurrentGate.Revision)
	}
	// records 归一化成空数组：nil 会序列化成 JSON `null`，
	// 前端 `ledger.records.length` 直接崩，整个界面白屏（实测踩到）。
	if records == nil {
		records = []signoff.Record{}
	}
	return map[string]any{
		"records": records, "effective": signed, "last": last,
		"signoffRequest": pending,
	}, nil
}

// saveBaseline 把某阶段签署时的产出指纹与门禁报告副本落盘。
func (c *core) saveBaseline(ctx context.Context, stage int, gateRev int64) error {
	files, err := impact.HashStageOutputs(c.root, stage)
	if err != nil {
		return err
	}
	checks := map[string]string{}
	var gateRaw json.RawMessage
	if latest, gerr := gate.Latest(c.store, stage); gerr == nil {
		if b, merr := json.Marshal(latest); merr == nil {
			gateRaw = b
		}
		for _, layer := range latest.Layers {
			for _, ck := range layer.Checks {
				checks[ck.CheckID] = ck.Status
			}
		}
	}
	m := &impact.Manifest{
		SchemaVersionValue: 1,
		Stage:              stage,
		ContentHash:        impact.ContentHash(files),
		SignedAt:           time.Now().UTC().Format(time.RFC3339),
		GateRevision:       gateRev,
		Files:              files,
		Checks:             checks,
	}
	_, err = impact.SaveBaseline(ctx, c.store, m, gateRaw, requestIDOr(""))
	return err
}

// impactAnalyze 执行影响分析，并把"证据失效"落成 T16/T17 与账本撤销。
func (c *core) impactAnalyze(ctx context.Context, p commandParams) (any, error) {
	baselines := map[int]*impact.Manifest{}
	stages := map[int]impact.StageState{}
	for i := 1; i <= 10; i++ {
		if st, err := workflow.Load(c.store, i); err == nil {
			stages[i] = impact.StageState{Stage: i, Status: string(st.Status)}
		}
		if m, err := impact.LatestBaseline(c.store, i); err == nil {
			baselines[i] = m
		}
	}

	reg := gate.DefaultRegistry()
	res, err := impact.Analyze(impact.Options{
		Root:      c.root,
		Changed:   p.ChangedFiles,
		Baselines: baselines,
		Stages:    stages,
		Specs:     reg.For,
	})
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "影响分析失败: " + err.Error()}
	}

	ledger := signoff.Open(c.root)
	type transitionOut struct {
		Stage      int    `json:"stage"`
		Transition string `json:"transition"`
		Status     string `json:"status"`
		Kind       string `json:"kind"`
	}
	transitions := make([]transitionOut, 0, len(res.AffectedStages))

	for _, a := range res.AffectedStages {
		if _, ok := stages[a.Stage]; !ok {
			continue // 阶段尚未创建，无需动作
		}
		in := workflow.Input{UpstreamAffects: true, Cause: a.Reason}
		r, saved, err := workflow.ApplyAndSave(ctx, c.store, a.Stage, workflow.EvUpstreamChange, in, requestIDOr(""))
		if err != nil || !r.Applied || saved == nil {
			continue
		}

		// 被撤销签署的阶段要写账本（docs/03 §6.5 的两种撤销原因）。
		if r.Transition == "T17" {
			rec := signoff.Record{Type: signoff.TypeRevoked}
			if a.Kind == impact.KindOwnOutput {
				rec.Reason = signoff.ReasonIntegrityFailed
				rec.Detail = "本阶段产出内容变更，签署基线不再匹配"
			} else {
				rec.Reason = signoff.ReasonUpstreamChanged
				rec.Upstream = a.Upstream
			}
			if _, lerr := ledger.Append(a.Stage, rec); lerr != nil {
				return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "写撤销记录失败: " + lerr.Error()}
			}
		}

		transitions = append(transitions, transitionOut{
			Stage: a.Stage, Transition: r.Transition, Status: string(saved.Status), Kind: a.Kind,
		})
	}

	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "impact.analyzed", "revision": rev,
		"changedFiles": len(res.ChangedFiles), "affectedStages": len(res.AffectedStages),
	})
	return map[string]any{
		"analysis":    res,
		"transitions": transitions,
		"revision":    rev,
	}, nil
}

// baselineHash 计算阶段产出的内容指纹（M1 简化：对 context/ 下所有文件做内容寻址）。
// 用途：签署绑定产出内容；内容变了要触发 T17 撤销（docs/03 §6.5）。
func baselineHash(root string) (string, error) {
	base := filepath.Join(root, "context")
	var files []string
	err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)

	h := sha256.New()
	for _, rel := range files {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func joinStrings(ss []string, sep string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += sep
		}
		out += s
	}
	return out
}

// stageStatusProvider 让门禁求值能查询阶段状态（跨阶段检查用），
// 同时不把 workflow 的类型泄漏进 gate 包。
func (c *core) stageStatusProvider() func(int) (string, bool) {
	return func(stage int) (string, bool) {
		st, err := workflow.Load(c.store, stage)
		if err != nil {
			return "", false
		}
		return string(st.Status), true
	}
}

// —— 项目命令 ——

// projectInit 初始化项目：写 gameflow.yaml 并补齐十阶段文档（幂等）。
func (c *core) projectInit(ctx context.Context, p commandParams) (any, error) {
	unlock := c.stageLocks.Lock(p.StageID)
	defer unlock()

	cfg := project.Default(p.Name)
	if p.Name == "" {
		cfg.Project.Name = "未命名项目"
	}
	res, err := project.Init(ctx, c.store, cfg)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "初始化项目失败: " + err.Error()}
	}
	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "project.initialized", "revision": rev,
		"created": len(res.Created), "existing": len(res.Existing),
	})
	return res, nil
}

// —— 门禁命令 ——

// gateRun 求值一次门禁并落盘。
//
// L2（视觉验收）是否进入检查清单由**项目配置** project.vision.enabled 决定
// （不是"当前有没有连图像能力的 agent"——那样会让门禁结论随运行期状态漂移）。
// 声明了 L2 但没有评分卡时，求值按 G8 返回 error（而不是静默通过）。
func (c *core) gateRun(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	rep, gateRev, cleared, rechecked, recheckStage, err := c.evaluateAndSaveGate(ctx, p.StageID, p.RequestID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: err.Error()}
	}

	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type":         "gate.reported",
		"revision":     rev,
		"stageId":      p.StageID,
		"gateRevision": gateRev,
		"overall":      rep.Overall,
		"blocking":     rep.Blocking,
		"warnings":     rep.Warnings,
		"staleCleared": cleared,
	})
	if cleared {
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type": "stale.cleared", "revision": rev, "stageId": p.StageID,
		})
	}
	if rechecked {
		// 已签署阶段重跑门禁（G10）会置 needsReconfirm 并更新 gateRevision。
		// reconfirmed 账本记录与事件由调用方（gateRun）负责——它知道请求上下文。
		c.emitReconfirmedIfNeeded(p.StageID, gateRev, recheckStage)
		c.emitStageChanged(recheckStage, "")
	}

	// gatable 阶段：门禁求值后自动推进（T7 reviewing / T8 halted）。
	// 否则手动 gate/run 会停在 gatable，要人再发一次 EVALUATE（实测踩到过）。
	var advanced map[string]any
	stageAfter := recheckStage
	if st, serr := workflow.Load(c.store, p.StageID); serr == nil {
		stageAfter = st
		if st.Status == workflow.StatusGatable {
			in := workflow.Input{Gate: &workflow.GateFacts{
				Overall: rep.Overall, Revision: gateRev, Path: gate.RelPath(p.StageID, gateRev),
			}}
			// requestId 必须与 gate/run 自身区分开：两者共用同一个 id 会触发
			// 幂等冲突（conflict:request_id），表现为"门禁 pass 但状态不推进"（实测踩到过）。
			evalRID := requestIDOr("")
			if p.RequestID != "" {
				evalRID = projectstore.RequestID(p.RequestID + ":evaluate")
			}
			ares, asaved, aerr := workflow.ApplyAndSave(ctx, c.store, p.StageID,
				workflow.EvEvaluate, in, evalRID)
			if aerr != nil {
				advanced = map[string]any{"error": aerr.Error()}
			} else if !ares.Applied {
				advanced = map[string]any{"rejected": ares.Reason}
			}
			if aerr == nil && ares.Applied && asaved != nil {
				c.emitStageChanged(asaved, ares.Transition)
				stageAfter = asaved
				advanced = map[string]any{"transition": ares.Transition, "status": string(asaved.Status)}
				_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
					"type": "orchestrator.advanced", "stageId": p.StageID,
					"transition": ares.Transition, "status": string(asaved.Status), "auto": true,
				})
			}
		}
	}

	return map[string]any{
		"advanced":     advanced,
		"report":       rep,
		"gateRevision": gateRev,
		// 契约要求相对 gameflow/ 的路径（docs/06 §3.3）。
		// DocID 是存储路径（gameflow/gates/...），不能直接暴露给调用方——
		// 第 42 轮修过同类问题，这里漏了一处（实测发现）。
		"path":         gate.RelPath(p.StageID, gateRev),
		"revision":     rev,
		"staleCleared": cleared,
		"rechecked":    rechecked,
		"stage":        stageAfter,
	}, nil
}

// evaluateAndSaveGate 求值一次门禁、落报告、并按需清除 stale。
// 自动编排与手动命令共用这一条路径，保证行为一致。
func (c *core) evaluateAndSaveGate(ctx context.Context, stageID int, requestID string) (
	gate.Report, int64, bool, bool, *workflow.Stage, error,
) {
	var zero gate.Report
	reg := gate.DefaultRegistry()
	gateRev, err := gate.NextGateRevision(c.root, stageID)
	if err != nil {
		return zero, 0, false, false, nil, fmt.Errorf("取门禁修订号失败: %w", err)
	}
	// **在写文件之前**登记"Core 即将广播这个 gateRevision"。
	//
	// 为什么要抢在前面：`gate.Save` 一落盘，store watcher 可能立刻收到
	// 文件变更并广播"mcp"来源的 gate.reported——如果登记在后面，
	// 就是典型的检查-使用竞态，去重必然漏判（实测确实漏了）。
	selfEmittedGate.Store(fmt.Sprintf("%d/%d", stageID, gateRev), true)
	cfgForGate := c.projectConfig()
	opts := gate.Options{
		Now:         time.Now(),
		StageStatus: c.stageStatusProvider(),
		// G9：项目显式禁用的阶段在跨阶段验收中记 n/a，不阻塞。
		IsStageDisabled: func(s int) bool { return cfgForGate.IsStageDisabled(s) },
	}

	// 项目是否启用视觉验收：由 agent 能力决定（配置了 vision 角色且支持图像）。
	// 启用 → 用带 L2 检查项的注册表；未启用 → 保持"不适用"，而不是静默通过。
	// 注意：真值来自 agent 能力探测，不是硬编码。
	// L2 是否进入清单由**项目配置**决定（稳定），而非当前连接了哪些 agent。
	// 每次现读：project/init 可能在 core 启动后才落盘配置。
	visionEnabled := c.projectConfig().Project.Vision.IsEnabled()

	var specs []gate.Spec
	// 软依赖检查（docs/03 §1.1）：不阻止开工，但门禁时提示上游未完成。
	if sp := gate.SoftDepsSpec(stageID); sp != nil {
		specs = append(specs, *sp)
	}
	// 项目自定义检查项（docs/03 §8）：只能加严或新增，不能减少模板基线。
	// 校验放在求值时而非配置加载时：配置可能被手改，
	// 非法定义必须在门禁阶段被拒绝（否则等于静默放行）。
	if custom := gate.SpecsFor(cfgForGate.CustomChecks, stageID); len(custom) > 0 {
		specs = append(specs, custom...)
	}
	// 阶段 9：追加引擎相关检查（由 EngineAdapter 提供，门禁不依赖引擎 SDK）。
	if stageID == 9 {
		specs = append(specs, c.engineGateChecks()...)
	}
	if visionEnabled {
		visionReg := reg.WithVision()
		// 合并：引擎检查（阶段 9）不能被视觉注册表覆盖掉。
		specs = append(specs, visionReg.For(stageID)...)
		var l2IDs []string
		for _, sp := range specs {
			if sp.Layer == 2 {
				l2IDs = append(l2IDs, sp.ID)
			}
		}
		if len(l2IDs) > 0 {
			// 声明了 L2 → 必须给出评分卡来源；缺卡由 L2Results 记 error。
			opts.Vision = &gate.VisionOptions{
				CheckIDs: l2IDs,
				Cards:    vision.LoadCards(c.root, stageID, l2IDs),
			}
		}
	} else {
		specs = append(specs, reg.For(stageID)...)
	}
	// 自定义检查项必须合法：ID 前缀、不与基线同名、severity 可辨识。
	// 不合法的定义直接让门禁 error——不能"忽略掉继续跑"。
	if len(cfgForGate.CustomChecks) > 0 {
		baseline := gate.DefaultRegistry().For(stageID)
		if verr := gate.ValidateCustomSpecs(cfgForGate.CustomChecks, baseline); verr != nil {
			return zero, 0, false, false, nil,
				fmt.Errorf("自定义检查项非法（docs/03 §8）: %w", verr)
		}
	}

	rep := gate.Evaluate(ctx, c.root, stageID, specs, opts)
	out, err := gate.Save(ctx, c.store, &rep, gateRev, requestIDOr(requestID))
	if err != nil {
		return zero, 0, false, false, nil, fmt.Errorf("保存门禁报告失败: %w", err)
	}
	if out.Status != projectstore.StatusOK {
		return zero, 0, false, false, nil, fmt.Errorf("保存门禁报告失败: %s", out.Status)
	}
	// 逐项广播 check.evaluated（docs/03 §2.3 L-check 层）。
	//
	// 与 gate.reported 的分工：门禁事件只带汇总（overall/blocking/warnings），
	// 逐项结果落在 gates/<stage>/<rev>.json。L-check 事件让 UI 与事件日志
	// 能看到"每一条检查是怎么判的"——诊断时不必再去翻报告文件。
	//
	// 量级可控：每阶段 3–8 项（实测），不会造成事件风暴。
	c.emitCheckEvaluated(stageID, gateRev, rep)

	cleared, rechecked, st, err := workflow.Recheck(ctx, c.store, stageID,
		workflow.GateRef{Revision: gateRev, Overall: rep.Overall, Path: gate.RelPath(stageID, gateRev)},
		requestIDOr(""))
	if err != nil {
		return zero, 0, false, false, nil, fmt.Errorf("复核落盘失败: %w", err)
	}
	return rep, gateRev, cleared, rechecked, st, nil
}

// gateGet 返回某阶段最新一次门禁报告。
func (c *core) gateGet(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	rep, err := gate.Latest(c.store, p.StageID)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "门禁报告不存在: " + err.Error()}
	}
	return map[string]any{"report": rep}, nil
}

func (c *core) emitStageChanged(st *workflow.Stage, transition string) {
	c.emitStageTransition(st, transition, "", "")
}

// emitStageTransition 广播带 from/to 的阶段转移事件。
//
// docs/06 §3.7 的事件日志 schema 要求 from/to/transition/actor 齐全——
// 没有 from/to 时，"这个阶段当时从哪来、到哪去"就只能靠猜，
// 审计链条（G10）断在第一步。
func (c *core) emitStageTransition(st *workflow.Stage, transition string, from, to any) {
	rev := c.bump()
	payload := map[string]any{
		// 文档规定 stage.transition 是唯一的"阶段状态变更"事件类型
		// （docs/03 §2.3）。早期这里用了自创的 "stage.changed"，
		// 属于封闭集合被违反的实例——已改回登记类型。
		"type":       string(ipc.EventStageTransition),
		"revision":   rev,
		"stageId":    st.ID,
		"status":     st.Status,
		"revisionOf": st.RevisionValue,
		"transition": transition,
		"actor":      "orchestrator",
	}
	if from != nil && from != "" {
		payload["from"] = from
	}
	if to != nil && to != "" {
		payload["to"] = to
	}
	_ = c.srv.Notify(ipc.MethodEvent, payload)
}

// emitStageApplied 是"状态机 Apply 之后"的统一广播入口（带 from/to）。
func (c *core) emitStageApplied(saved *workflow.Stage, res workflow.Result) {
	if saved == nil {
		return
	}
	c.emitStageTransition(saved, res.Transition, string(res.From), string(res.To))

	// 广播状态机声明的**其余 effect**。
	//
	// 缺陷（第 106 轮发现）：`Effects` 里的声明会被转成 `Result.Events`，
	// 但**没有任何地方消费 `Result.Events`**——于是这些事件从未到达 IPC。
	// 实测受影响的有 `signoff.revoked`（T17 上游变更撤销签署）与
	// `signoff.reopened`（T14 重开阶段）——两者都会把 `Signoff` 清空，
	// 却没有任何事件告诉 UI "签署已被撤销"。这是 G10（不可篡改、可审计）
	// 的实质缺口：账本层面少了"撤销"这一笔。
	//
	// 注意：只广播**登记在封闭集里**的类型。`Effects` 里还有
	// auto.evaluate / session.created 这类**内部指令**，它们不是 IPC 事件。
	for _, e := range res.Events {
		if e.Type == "stage.transition" {
			continue // 已单独广播
		}
		if !ipc.IsRegistered(e.Type) {
			continue // 内部指令，不是 IPC 事件
		}
		// 已有**专用广播路径**的事件不在这里重复发。
		//
		// 注意：只排除**确实有另一条广播路径**的事件。
		// 第 106 轮我一度把 stale.marked / stale.cleared 也列进来，但它们的
		// 唯一发送点就是 Effects——排除等于**彻底不广播**（回归缺陷，
		// 第 114 轮通过可达性审计发现）。
		switch e.Type {
		case string(ipc.EventSignoffSigned), // signoff/sign 命令自己发（带 gateRevision/baselineHash）
			string(ipc.EventGateReported),    // gate/run 与 store watcher 发（带 overall/blocking）
			string(ipc.EventReviewCompleted): // review/submit 与 store watcher 发（带 verdict）
			continue
		}
		rev := c.bump()
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
			"type": e.Type, "revision": rev, "stageId": saved.ID,
			"transition": e.Transition,
			"from":       e.From, "to": e.To,
		})
	}
}

// requestIDOr 生成幂等键：调用方给了就用调用方的（重试可重放），否则新建。
func requestIDOr(given string) projectstore.RequestID {
	if given != "" {
		return projectstore.RequestID(given)
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return projectstore.RequestID(fmt.Sprintf("req-%d", time.Now().UnixNano()))
	}
	return projectstore.RequestID(fmt.Sprintf("req-%d-%s", time.Now().UnixNano(), hex.EncodeToString(b[:])))
}

// shutdown 关闭所有会话与 agent（不留下僵尸进程，docs/00 P4）。
func (c *core) shutdown() {
	shutdownCtx, cancelSessions := context.WithTimeout(context.Background(), 3*time.Second)
	c.closeSessions(shutdownCtx)
	cancelSessions()

	c.mu.Lock()
	agents := make([]acpclient.AgentHandle, 0, len(c.agents))
	for id, h := range c.agents {
		agents = append(agents, h)
		delete(c.agents, id)
	}
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, h := range agents {
		_ = h.Close(ctx)
	}
	_ = c.srv.Flush()
}

// feedBackToProducer 把审查 FAIL 的结构化意见自动发给产出者（T10 的副作用）。
//
// 与 revise/request 的区别：那条是"人主动否决"，这条是"审查者判 FAIL 后系统自动返工"。
// 两者共用同一份结构化意见拼装逻辑（buildReviewFeedback），保证 agent 拿到一致的信息。
func (c *core) feedBackToProducer(ctx context.Context, stageID, round int, agentID string) error {
	c.mu.Lock()
	sess := c.sessions[sessionKey(stageID, RoleProducer)]
	c.mu.Unlock()

	if sess == nil {
		if agentID == "" {
			agentID = "mock"
		}
		c.mu.Lock()
		agent, ok := c.agents[agentID]
		c.mu.Unlock()
		if !ok {
			return fmt.Errorf("没有可用的产出者会话（先 agent/connect + session/open）")
		}
		openIn := acpclient.OpenSessionInput{Cwd: c.root}
		if c.toolsBin != "" {
			openIn.MCPServers = []acpclient.MCPServerConfig{{
				Name: "gameflow", Command: c.toolsBin, Args: []string{"--project", c.root},
			}}
		}
		handle, err := agent.OpenSession(ctx, openIn)
		if err != nil {
			return fmt.Errorf("创建产出者会话失败: %w", err)
		}
		sess = &agentSession{stageID: stageID, role: RoleProducer, agentID: agentID, handle: handle}
		c.mu.Lock()
		c.sessions[sessionKey(stageID, RoleProducer)] = sess
		c.mu.Unlock()
		c.startSessionBridge(sess)
	}

	feedback := c.buildReviewFeedback(stageID, round)
	if feedback == "" {
		return fmt.Errorf("没有可回灌的审查意见")
	}
	go func(s *agentSession, text string) {
		_, _ = s.handle.Prompt(context.Background(), acpclient.PromptInput{
			Blocks: []acpclient.PromptBlock{{Kind: "text", Text: text}},
		})
	}(sess, feedback)
	return nil
}

// StageUsage 是单个阶段的用量（N6 成本面板的行）。
type StageUsage struct {
	Stage        int      `json:"stage"`
	Name         string   `json:"name,omitempty"`
	InputTokens  int64    `json:"inputTokens"`
	OutputTokens int64    `json:"outputTokens"`
	CostUSD      *float64 `json:"costUsd"`
	RunMs        int64    `json:"runMs"`
}

// UsageSummary 是项目级用量汇总。
type UsageSummary struct {
	Stages []StageUsage `json:"stages"`
	Total  struct {
		InputTokens  int64    `json:"inputTokens"`
		OutputTokens int64    `json:"outputTokens"`
		CostUSD      *float64 `json:"costUsd"`
	} `json:"total"`
}

// usageSummary 汇总项目/阶段的用量与费用（N6 成本面板的数据源）。
//
// 只做聚合，不做估算：所有数字都来自 agent 上报的 usage。
func (c *core) usageSummary(ctx context.Context, p commandParams) (any, error) {
	out := UsageSummary{}
	var totalCost float64
	haveCost := false

	for i := 1; i <= 10; i++ {
		st, err := workflow.Load(c.store, i)
		if err != nil {
			continue
		}
		out.Stages = append(out.Stages, StageUsage{
			Stage: i, Name: st.Name,
			InputTokens: st.Usage.InputTokens, OutputTokens: st.Usage.OutputTokens,
			CostUSD: st.Usage.CostUSD, RunMs: st.Usage.RunMs,
		})
		out.Total.InputTokens += st.Usage.InputTokens
		out.Total.OutputTokens += st.Usage.OutputTokens
		if st.Usage.CostUSD != nil {
			totalCost += *st.Usage.CostUSD
			haveCost = true
		}
	}
	if haveCost {
		out.Total.CostUSD = &totalCost
	}
	return out, nil
}

// visionAvailable 判断项目是否具备视觉验收能力。
//
// 真值来自 agent 能力探测（promptCapabilities.image），而不是配置项或硬编码：
// 没连上任何支持图像的 agent，就当作"没有视觉验收能力"，L2 保持不适用；
// 一旦有，L2 就进入检查清单，缺评分卡即 error。
func (c *core) visionAvailable(preferredAgent string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if preferredAgent != "" {
		if h, ok := c.agents[preferredAgent]; ok {
			return h.Caps().PromptImage
		}
	}
	for _, h := range c.agents {
		if h.Caps().PromptImage {
			return true
		}
	}
	return false
}

// animationArtifact 读取阶段 8 的动画配置表与 QC 指标，供帧动画查看器使用（docs/04 §3.2）。
//
// 只读：不解析帧图片本身（那是前端的事），只把配置与 QC 交给 UI。
func (c *core) animationArtifact(ctx context.Context, p commandParams) (any, error) {
	rel := "context/08_动画配置表.json"
	full := filepath.Join(c.root, filepath.FromSlash(rel))
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "动画配置表不存在（阶段 8 尚未产出）: " + rel}
	}
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "动画配置表不是合法 JSON: " + err.Error()}
	}

	// QC 报告（sprite_cut 的 report.json）也一并返回，前端用于阈值着色。
	var qc map[string]any
	if qb, qerr := os.ReadFile(filepath.Join(c.root, "context", "08_reports", "report.json")); qerr == nil {
		_ = json.Unmarshal(qb, &qc)
	}
	return map[string]any{"config": cfg, "qc": qc, "path": rel}, nil
}

// canvasArtifact 读取画板语义 + 布局 + 诊断（docs/04 §1）。
func (c *core) canvasArtifact(ctx context.Context, p commandParams) (any, error) {
	boardID := p.BoardID
	if boardID == "" {
		boardID = "b_concept"
	}

	var board canvas.Board
	// 注意：项目刚初始化、画板还没建时，下面读失败会走"空画板"分支——
	// 必须显式返回 **空数组** 而不是 nil。nil 序列化成 JSON null，
	// 前端 `.length` / `.map` 直接崩，表现为整个界面白屏（实测踩到）。
	b, err := c.store.Read(projectstore.DocID(canvas.BoardDocID(boardID)))
	if err != nil {
		// 画板不存在**不是错误**——这是新项目的常态。
		//
		// 早期直接返回 RPC 错误，前端 catch 后置空 → 画布标签永远是空的，
		// 用户以为"没有画布功能"（实测反馈）。改为返回一个空画板骨架，
		// 让 UI 能画出空白画布并给出引导。
		empty := canvas.Board{SchemaVersionValue: canvas.SchemaVersion, ID: boardID, Title: "概念板"}
		if empty.Nodes == nil {
			empty.Nodes = []canvas.Node{}
		}
		if empty.Edges == nil {
			empty.Edges = []canvas.Edge{}
		}
		var layout *canvas.Layout
		return canvas.Combine(c.root, &empty, layout), nil
	}
	if err := json.Unmarshal(b, &board); err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "画板文件解析失败: " + err.Error()}
	}

	// 布局缺失不算错误：UI 会用默认排版
	var layout *canvas.Layout
	if lb, lerr := c.store.Read(projectstore.DocID(canvas.LayoutDocID(boardID))); lerr == nil {
		var l canvas.Layout
		if json.Unmarshal(lb, &l) == nil {
			layout = &l
		}
	}

	return canvas.Combine(c.root, &board, layout), nil
}

// timelineArtifact 读取导演台时间线（docs/04 §2）。
//
// 读取时顺手做一次校验并把问题返回给 UI——损坏的时间线不能静默渲染。
func (c *core) timelineArtifact(ctx context.Context, p commandParams) (any, error) {
	id := p.TimelineID
	if id == "" {
		id = "tl_intro"
	}
	rel := director.DocID(id)
	b, err := c.store.Read(projectstore.DocID(rel))
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "时间线不存在: " + id}
	}
	var tl director.Timeline
	if err := json.Unmarshal(b, &tl); err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "时间线解析失败: " + err.Error()}
	}
	problems := []string{}
	if err := director.Validate(&tl); err != nil {
		problems = append(problems, err.Error())
	}
	// 动画帧数（预演算帧索引用）：读阶段 8 的动画配置表
	animFrames := map[string]int{}
	if ab, aerr := c.store.Read(projectstore.DocID("context/08_动画配置表.json")); aerr == nil {
		var cfg struct {
			Animations []struct {
				ID     string   `json:"id"`
				Frames []string `json:"frames"`
			} `json:"animations"`
		}
		if json.Unmarshal(ab, &cfg) == nil {
			for _, a := range cfg.Animations {
				animFrames[a.ID] = len(a.Frames)
			}
		}
	}
	return map[string]any{"timeline": tl, "path": rel, "problems": problems, "animFrames": animFrames}, nil
}

// —— 引擎命令（docs/02 §4.4）——

// engineList 返回全部引擎的能力矩阵（UI 用它显示"哪些能做、哪些暂缓"）。
func (c *core) engineList(ctx context.Context, p commandParams) (any, error) {
	reg := engine.DefaultRegistry()
	in := engine.EngineContext{ProjectRoot: c.root, GameDir: filepath.Join(c.root, "game")}
	return map[string]any{"engines": reg.DescribeAll(ctx, in)}, nil
}

func (c *core) engineAdapter(p commandParams) (engine.EngineAdapter, engine.EngineContext, error) {
	reg := engine.DefaultRegistry()
	id := engine.EngineID(p.EngineID)
	if id == "" {
		id = engine.EnginePhaser
	}
	a, ok := reg.Get(id)
	if !ok {
		return nil, engine.EngineContext{}, &ipc.RPCError{
			Code: ipc.CodeInvalidParams, Message: "未知引擎: " + string(id)}
	}
	in := engine.EngineContext{
		ProjectRoot:   c.root,
		GameDir:       filepath.Join(c.root, "game"),
		EngineVersion: p.EngineVersion,
	}
	return a, in, nil
}

func (c *core) engineScaffold(ctx context.Context, p commandParams) (any, error) {
	a, in, err := c.engineAdapter(p)
	if err != nil {
		return nil, err
	}
	tpl := engine.Template(p.Template)
	if tpl == "" {
		switch a.ID() {
		case engine.EngineMelonJS:
			tpl = engine.TemplateMelonJS
		default:
			tpl = engine.TemplatePhaser4
		}
	}
	res, err := a.Scaffold(ctx, in, engine.ScaffoldOptions{Template: tpl})
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "脚手架失败: " + err.Error()}
	}
	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "engine.scaffolded", "revision": rev, "engine": a.ID(),
	})
	return res, nil
}

func (c *core) engineBuild(ctx context.Context, p commandParams) (any, error) {
	a, in, err := c.engineAdapter(p)
	if err != nil {
		return nil, err
	}
	res, err := a.Build(ctx, in, engine.BuildOptions{})
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "构建失败: " + err.Error()}
	}
	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "engine.built", "revision": rev, "engine": a.ID(), "ok": res.OK,
	})
	return res, nil
}

func (c *core) engineDiagnostics(ctx context.Context, p commandParams) (any, error) {
	a, in, err := c.engineAdapter(p)
	if err != nil {
		return nil, err
	}
	diags, err := a.Diagnostics(ctx, in)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "诊断失败: " + err.Error()}
	}
	return map[string]any{"engine": a.ID(), "diagnostics": diags}, nil
}

// engineGateChecks 把 EngineAdapter 的能力映射成门禁检查（docs/03 §3.3 阶段 9）。
//
// 注意：这里只用到 engine 包的接口与统一结果，gate 包本身不 import 引擎。
func (c *core) engineGateChecks() []gate.Spec {
	reg := engine.DefaultRegistry()
	id := engine.EngineID(c.engineID)
	if id == "" {
		id = engine.EnginePhaser
	}
	adapter, ok := reg.Get(id)
	in := engine.EngineContext{
		ProjectRoot:   c.root,
		GameDir:       filepath.Join(c.root, "game"),
		EngineVersion: c.engineVersion,
	}
	if !ok {
		return []gate.Spec{{
			ID: "engine.available", Layer: 1, Title: "引擎适配器可用",
			Severity: gate.SeverityBlocking, Kind: gate.KindFileExists,
			Paths: []string{"game/package.json"},
		}}
	}

	check := func(checkID, title string, fn func(context.Context) engine.EngineResult) gate.EngineCheck {
		return gate.EngineCheck{
			ID: checkID, Title: title, Severity: gate.SeverityBlocking,
			Run: func(ctx context.Context, root string) gate.CheckResult {
				res := fn(ctx)
				if res.OK {
					return gate.CheckResult{CheckID: checkID, Layer: 1, Title: title,
						Severity: gate.SeverityBlocking, Status: gate.StatusPass,
						Detail: "通过", DurationMS: res.DurationMS}
				}
				detail := "失败"
				if len(res.Diagnostics) > 0 {
					detail = res.Diagnostics[0].Message
				} else if res.ExitCode != 0 {
					detail = fmt.Sprintf("退出码 %d", res.ExitCode)
				}
				return gate.CheckResult{CheckID: checkID, Layer: 1, Title: title,
					Severity: gate.SeverityBlocking, Status: gate.StatusFail,
					Detail: detail, DurationMS: res.DurationMS}
			},
		}
	}

	// 暂缓引擎：检查必须 error（不是 pass、也不是普通 fail）
	if adapter.Support() == engine.EngineDeferred {
		return []gate.Spec{{
			ID: "engine.available", Layer: 1, Title: "引擎适配器可用",
			Severity: gate.SeverityBlocking, Kind: gate.KindFileExists,
			Paths: []string{"game/package.json"},
		}}
	}

	// 三路线确定性回放（docs/03 §6.2）：阶段 9 的核心证据。
	// 剧本来自阶段 5 的产出，放在 context/05_scenarios/。
	replayCheck := gate.EngineCheck{
		ID: "engine.replay.three_routes", Title: "三路线确定性回放",
		Severity: gate.SeverityBlocking,
		Run: func(ctx context.Context, root string) gate.CheckResult {
			res := c.runThreeRoutes(ctx, adapter, in)
			st := gate.StatusPass
			if !res.ok {
				st = gate.StatusFail
			}
			return gate.CheckResult{
				CheckID: "engine.replay.three_routes", Layer: 1,
				Title: "三路线确定性回放", Severity: gate.SeverityBlocking,
				Status: st, Detail: res.detail,
			}
		},
	}

	return append(gate.EngineChecks(replayCheck), gate.EngineChecks(
		check("engine.project_files", "引擎工程文件齐备", func(ctx context.Context) engine.EngineResult {
			diags, err := adapter.Diagnostics(ctx, in)
			ok := err == nil
			for _, d := range diags {
				if d.Severity == "error" {
					ok = false
				}
			}
			return engine.EngineResult{Engine: id, OK: ok, Diagnostics: diags}
		}),
		check("engine.build", "引擎构建通过", func(ctx context.Context) engine.EngineResult {
			res, err := adapter.Build(ctx, in, engine.BuildOptions{})
			if err != nil {
				return engine.EngineResult{Engine: id, OK: false,
					Diagnostics: []engine.Diagnostic{{Severity: "error", Message: err.Error()}}}
			}
			return res
		}),
	)...)
}

// threeRouteOutcome 是三路线回放的结果汇总。
type threeRouteOutcome struct {
	ok     bool
	detail string
}

// runThreeRoutes 跑三路线剧本并判定（docs/03 §6.2）。
//
// 硬要求：剧本必须齐三份、每条路线都要回放、同一剧本跑两次哈希必须一致。
// 任何一条不满足都 fail——尤其是"确定性"这一条，它是机器试玩的前提。
func (c *core) runThreeRoutes(ctx context.Context, adapter engine.EngineAdapter,
	in engine.EngineContext) threeRouteOutcome {

	dir := filepath.Join(c.root, "context", "05_scenarios")
	scripts, err := engine.LoadRouteScripts(dir)
	if err != nil {
		return threeRouteOutcome{false, err.Error()}
	}

	results := map[string]engine.ReplayResult{}
	var problems []string
	for _, route := range []string{"expert", "novice", "idle"} {
		sc := scripts.Routes[route]
		res, rerr := adapter.RunScenario(ctx, in, sc)
		if rerr != nil {
			problems = append(problems, route+": "+rerr.Error())
			continue
		}
		results[route] = res
	}

	if len(results) < 3 {
		problems = append(problems, "有路线未能回放")
		return threeRouteOutcome{false, strings.Join(problems, "；")}
	}

	// 1) 三路线语义判定
	verdicts := engine.JudgeRoutes(results, engine.DefaultRoutes())
	for _, v := range verdicts {
		if !v.OK {
			problems = append(problems, fmt.Sprintf("%s: %s", v.Route, v.Reason))
		}
	}

	// 2) 确定性校验：expert 再跑一次，逐帧哈希必须一致
	again, rerr := adapter.RunScenario(ctx, in, scripts.Routes["expert"])
	if rerr != nil {
		problems = append(problems, "确定性复跑失败: "+rerr.Error())
	} else if ok, frame, msg := engine.DeterminismCheck(results["expert"], again); !ok {
		problems = append(problems, fmt.Sprintf("回放不确定（第 %d 帧）: %s", frame, msg))
	}

	if len(problems) > 0 {
		return threeRouteOutcome{false, strings.Join(problems, "；")}
	}
	return threeRouteOutcome{true, fmt.Sprintf("三路线通过，expert 共 %d 帧且回放确定",
		results["expert"].Ticks)}
}

// finalizeSignoff 是一次已生效签署的收尾：算基线指纹、写 append-only 账本、
// 存 content-addressed 基线（影响分析依赖它）。
//
// 所有签署入口都必须调用它——状态机说"成了"但账本/基线缺失，
// 就等于失去了可审计的签署历史与影响分析能力。
func (c *core) finalizeSignoff(ctx context.Context, st *workflow.Stage) error {
	if st == nil {
		return fmt.Errorf("缺少阶段快照")
	}
	gateRev := int64(0)
	if st.CurrentGate != nil {
		gateRev = st.CurrentGate.Revision
	}

	// baselineHash 由签署路径提供（signoff/sign 计算；stage/apply SIGN 也走同一收尾）。
	// signedAt 已由状态机的 T12 写入——这里只做账本与基线落盘。
	baseline := ""
	if st.Signoff != nil {
		baseline = st.Signoff.BaselineHash
	}
	if baseline == "" {
		b, berr := baselineHash(c.root)
		if berr != nil {
			return fmt.Errorf("计算基线指纹失败: %w", berr)
		}
		baseline = b
	}

	ledger := signoff.Open(c.root)
	if _, err := ledger.Append(st.ID, signoff.Record{
		Type:         signoff.TypeSigned,
		By:           "user:local",
		At:           time.Now().UTC().Format(time.RFC3339),
		GateRevision: gateRev,
		BaselineHash: baseline,
	}); err != nil {
		return fmt.Errorf("写签署账本失败: %w", err)
	}

	// 记录内容寻址基线：影响分析以它为"签署时的产出指纹"（docs/03 §5.4）。
	if berr := c.saveBaseline(ctx, st.ID, gateRev); berr != nil {
		return fmt.Errorf("写基线失败: %w", berr)
	}
	return nil
}

// projectConfig 每次从磁盘读项目配置（不存在则返回默认值）。
//
// 为什么不缓存：project/init 可能发生在 core 启动之后，缓存会让配置静默失效；
// 配置文件很小，读取成本可忽略。
func (c *core) projectConfig() *project.Config {
	cfg, _, err := project.Load(c.root)
	if err != nil || cfg == nil {
		return project.Default("未命名项目")
	}
	return cfg
}

// visionSubmitHuman 是人工提交视觉评分卡的兜底路径（docs/03 §6.4）。
//
// 为什么需要它：L2 的证据必须由"看过图的人"给出结论。若 agent 不可用
// （未配置 / 不可达 / 环境损坏），阶段会永远卡在 "L2 缺评分卡 → error"，
// 整条流水线停住。人可以直接看图并提交评分卡——**这是运维必需的能力**，
// 而不是给 agent 开后门：评分规则仍由引擎计算（自报不一致会被拒）。
func (c *core) visionSubmitHuman(ctx context.Context, p commandParams) (any, error) {
	if p.StageID < 1 || p.StageID > 10 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "stageId 必须在 1..10 之间"}
	}
	if p.CheckID == "" {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "checkId 必填"}
	}
	if len(p.Dimensions) == 0 {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "dimensions 至少一个维度"}
	}

	// 只允许提交该阶段真实声明的 L2 检查项，避免伪造检查项绕过门禁。
	reg := gate.DefaultRegistry().WithVision()
	declared := false
	for _, sp := range reg.For(p.StageID) {
		if sp.Layer == 2 && sp.ID == p.CheckID {
			declared = true
			break
		}
	}
	if !declared {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: fmt.Sprintf("阶段 %d 没有声明 L2 检查项 %q", p.StageID, p.CheckID)}
	}

	// 依赖门岗同样适用（与 vision/request 一致）。
	if derr := c.requireDeps(p.StageID); derr != nil {
		return nil, derr
	}
	if st, err := workflow.Load(c.store, p.StageID); err == nil {
		if st.Status == workflow.StatusSigned {
			return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
				Message: "阶段已签署，如需重做请先 REOPEN"}
		}
	}

	by := p.By
	if by == "" {
		by = "human:local"
	}
	card := &vision.Scorecard{
		SchemaVersion: 1,
		Stage:         p.StageID,
		CheckID:       p.CheckID,
		Subject:       p.Subject,
		Dimensions:    p.Dimensions,
		Anomalies:     p.Anomalies,
		SubmittedBy:   by,
	}
	path, err := vision.SaveCard(ctx, c.store, c.root, card, requestIDOr(p.RequestID))
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "提交视觉评分卡失败: " + err.Error()}
	}

	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "vision.submitted", "revision": rev, "stageId": p.StageID,
		"checkId": p.CheckID, "verdict": card.Verdict, "by": by,
	})

	return map[string]any{
		"path": path, "checkId": p.CheckID, "verdict": card.Verdict,
		"computed": vision.Compute(card), "by": by,
	}, nil
}

// evaluateAndAdvance 求值门禁并按结果推进阶段（T7 reviewing / T8 halted）。
//
// 与 advanceAfterTurn 的后半段等价；抽出来让"手动 stage/apply AGENT_END"
// 与"agent 回合结束"走同一条编排逻辑，避免两套行为漂移。
func (c *core) evaluateAndAdvance(ctx context.Context, stageID int) {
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
		_ = c.srv.Notify(ipc.MethodEvent, map[string]any{"type": "stale.cleared", "stageId": stageID})
	}
	if rechecked {
		// 已签署阶段重跑门禁（G10）：置 needsReconfirm 并更新 gateRevision。
		c.emitReconfirmedIfNeeded(stageID, gateRev, recheckStage)
		c.emitStageChanged(recheckStage, "")
	}

	in := workflow.Input{Gate: &workflow.GateFacts{
		Overall: rep.Overall, Revision: gateRev, Path: gate.RelPath(stageID, gateRev),
	}}
	res, saved, err := workflow.ApplyAndSave(ctx, c.store, stageID, workflow.EvEvaluate, in, requestIDOr(""))
	if err != nil || !res.Applied || saved == nil {
		return
	}
	c.emitStageApplied(saved, res)
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": "orchestrator.advanced", "stageId": stageID,
		"transition": res.Transition, "status": string(saved.Status), "auto": true,
	})
}

// sessionSetConfig 设置会话级配置（模式/模型/推理等级）。
//
// agent 不支持时返回明确错误，UI 据此隐藏选择器——而不是假装成功。
func (c *core) sessionSetConfig(ctx context.Context, p commandParams) (any, error) {
	role := p.Role
	if role == "" {
		role = RoleProducer
	}
	c.mu.Lock()
	sess := c.sessions[sessionKey(p.StageID, role)]
	c.mu.Unlock()
	if sess == nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: fmt.Sprintf("阶段 %d 没有 %s 会话（先 session/open）", p.StageID, role)}
	}
	if p.OptionID == "" {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: "optionId 必填"}
	}

	in := acpclient.ConfigOptionInput{OptionID: p.OptionID, ValueID: p.ValueID, Boolean: p.BoolValue}
	if err := sess.handle.SetConfig(ctx, in); err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "设置会话配置失败: " + err.Error()}
	}
	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": string(ipc.EventConfigChanged), "revision": rev,
		"stageId": p.StageID, "role": role, "optionId": p.OptionID, "valueId": p.ValueID,
	})
	return map[string]any{"ok": true, "optionId": p.OptionID, "valueId": p.ValueID}, nil
}

// toolsStatus 描述 agent 侧编排工具的可用状态。
type toolsStatus struct {
	Configured bool   `json:"configured"`
	Path       string `json:"path,omitempty"`
	Hint       string `json:"hint,omitempty"`
}

// toolsStatus 报告 --tools-bin 是否配置以及可执行文件是否真的存在。
func (c *core) toolsStatus() toolsStatus {
	if c.toolsBin == "" {
		return toolsStatus{
			Configured: false,
			Hint: "未指定 --tools-bin。agent 将拿不到 gameflow_* 工具，" +
				"无法自检门禁或提交结构化审查。启动时加 --tools-bin <gameflow-tools 路径>",
		}
	}
	if _, err := os.Stat(c.toolsBin); err != nil {
		return toolsStatus{
			Configured: false, Path: c.toolsBin,
			Hint: "tools-bin 路径不存在: " + c.toolsBin + "（agent 侧工具不可用）",
		}
	}
	return toolsStatus{Configured: true, Path: c.toolsBin}
}

// signoffBaseline 取阶段签署的内容基线指纹（缺失时为空字符串）。
func signoffBaseline(st *workflow.Stage) string {
	if st == nil || st.Signoff == nil {
		return ""
	}
	return st.Signoff.BaselineHash
}

// emitReconfirmedIfNeeded 在"已签署阶段被重跑门禁"时写账本记录并广播事件。
//
// docs/03 §3.6 G10：产出内容变化 → T17 撤销签署；
// **单纯重跑检查（内容未变）→ 签署仍有效，但写 reconfirmed 记录并提示人重新确认**。
// 缺这一步时，签署绑定的 gateRevision 会与最新门禁脱节且无人知晓。
func (c *core) emitReconfirmedIfNeeded(stageID int, gateRev int64, st *workflow.Stage) {
	if st == nil || st.Status != workflow.StatusSigned || !st.Signoff.NeedsReconfirm {
		return
	}
	rec, lerr := signoff.Open(c.root).Append(stageID, signoff.Record{
		Type:         signoff.TypeReconfirmed,
		By:           "system:gate-rerun",
		At:           time.Now().UTC().Format(time.RFC3339),
		GateRevision: gateRev,
		BaselineHash: signoffBaseline(st),
	})
	rev := c.bump()
	payload := map[string]any{
		"type": "signoff.reconfirmed", "revision": rev,
		"stageId": stageID, "gateRevision": gateRev,
	}
	if lerr != nil {
		payload["error"] = lerr.Error()
	} else {
		payload["record"] = rec
	}
	_ = c.srv.Notify(ipc.MethodEvent, payload)
}

// str 安全取字符串字段。
func str(v any) string {
	s, _ := v.(string)
	return s
}

// pickDetail 从事件载荷里挑出适合写进日志的诊断字段。
//
// 不整包写入的原因：agent.event 之类载荷巨大（含完整流式内容），
// 且对"事后追溯决策"没有价值。
func pickDetail(payload map[string]any) map[string]any {
	keep := []string{
		"overall", "blocking", "warnings", "gateRevision", "verdict",
		"reason", "message", "agentId", "role", "round", "transition",
		"expected", "error", "by", "baselineHash", "status", "actor",
	}
	out := map[string]any{}
	for _, k := range keep {
		if v, ok := payload[k]; ok {
			// 数组过长（如 warnings 几十条）只留计数
			if arr, isArr := v.([]any); isArr && len(arr) > 5 {
				out[k+"Count"] = len(arr)
				continue
			}
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// emitCheckEvaluated 逐项广播门禁检查结果（docs/03 §2.3 L-check 层）。
//
// 只广播**非 pass** 的项与全部 L2 项是更省的做法，但这里全量广播：
// 每阶段仅 3–8 项，"看到每一条都通过了"本身对审计有价值
// （能证明"不是没跑，而是跑了并且过了"）。
func (c *core) emitCheckEvaluated(stageID int, gateRev int64, rep gate.Report) {
	// 层顺序固定，保证事件顺序可预期
	layerOrder := []string{"L0", "L1", "L2", "L3"}
	for _, layerName := range layerOrder {
		layer, ok := rep.Layers[layerName]
		if !ok {
			continue
		}
		for _, ck := range layer.Checks {
			rev := c.bump()
			payload := map[string]any{
				"type":         string(ipc.EventCheckEvaluated),
				"revision":     rev,
				"stageId":      stageID,
				"gateRevision": gateRev,
				"checkId":      ck.CheckID,
				"layer":        layerName,
				"status":       ck.Status,
				"title":        ck.Title,
			}
			if ck.Detail != "" {
				payload["detail"] = ck.Detail
			}
			// 证据流出（docs/03 §2.3 扩展登记表「检查项证据」）。
			//
			// 设计意图是让 UI/日志能拿到**细粒度证据**（指标值 / 文件路径 / 截图），
			// 而不只是"通过/失败"四个字。此前 `change.evaluated` 只带
			// checkId/status/title，Evidence 字段虽然算出来了却**从不外流**——
			// 这就是 `note`/`image` 两个事件类型"登记了但从未广播"的根因：
			// 它们的语义已被 `check.evaluated` 的 evidence 承载，无需独立事件。
			if len(ck.Evidence) > 0 {
				ev := make([]map[string]any, 0, len(ck.Evidence))
				for _, e := range ck.Evidence {
					m := map[string]any{"kind": e.Kind, "label": e.Label}
					if e.Value != nil {
						m["value"] = e.Value
					}
					if e.Path != "" {
						m["path"] = e.Path
					}
					ev = append(ev, m)
				}
				payload["evidence"] = ev
			}
			_ = c.srv.Notify(ipc.MethodEvent, payload)
		}
	}
}

// configSet 调整规范允许的可配置项（docs/03 §8）。
//
// **只有三项**可配：agent 角色绑定、MAX_ROUNDS、追加自定义检查项。
// 不可配置（产品不变量）：检查项 severity、基线启用状态、阶段集合/禁用。
// 后者不是"还没做"，是**设计上不允许**——否则"降级全部检查"就是一条
// 不需要任何 skip 开关的完整绕过链。
func (c *core) configSet(ctx context.Context, p commandParams) (any, error) {
	if p.ConfigKey == "" {
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "configKey 必填（当前支持 maxReviewRounds）"}
	}
	cfg, _, err := project.Load(c.root)
	if err != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "读配置失败: " + err.Error()}
	}

	var oldVal, newVal any
	switch p.ConfigKey {
	case "maxReviewRounds":
		if p.IntValue <= 0 {
			return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
				Message: "maxReviewRounds 必须为正整数"}
		}
		// 阶段级守卫（docs/03 §8）：阶段未进入 reviewing 前才允许改。
		// 未指定 stageId 时视为项目默认值调整，需所有阶段都还没进 reviewing。
		if p.StageID > 0 {
			st, lerr := workflow.Load(c.store, p.StageID)
			if lerr != nil {
				return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
					Message: fmt.Sprintf("阶段 %d 不存在", p.StageID)}
			}
			if gerr := project.CanAdjustMaxReviewRounds(st); gerr != nil {
				return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: gerr.Error()}
			}
		} else {
			for s := 1; s <= 10; s++ {
				st, lerr := workflow.Load(c.store, s)
				if lerr != nil {
					continue
				}
				if gerr := project.CanAdjustMaxReviewRounds(st); gerr != nil {
					return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: gerr.Error()}
				}
			}
		}
		oldVal = cfg.Limits.MaxReviewRounds
		cfg.Limits.MaxReviewRounds = p.IntValue
		newVal = p.IntValue
	case "disabledStages":
		// 阶段禁用（docs/03 §8）：只能在**新建项目时**声明；
		// 模板冻结后（有阶段已签署）不许再改——禁用一个已签署阶段
		// 等于抹掉它的验收证据，是一条绕过链。
		var stages []*workflow.Stage
		for s := 1; s <= 10; s++ {
			if doc, lerr := workflow.Load(c.store, s); lerr == nil {
				stages = append(stages, doc)
			}
		}
		if verr := project.ValidateStageSetChange(stages, false); verr != nil {
			return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams, Message: verr.Error()}
		}
		for _, s := range p.IntList {
			if s < 1 || s > 10 {
				return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
					Message: fmt.Sprintf("disabledStages 只能包含 1..10，收到 %d", s)}
			}
		}
		oldVal = cfg.Project.DisabledStages
		cfg.Project.DisabledStages = p.IntList
		newVal = p.IntList

	default:
		return nil, &ipc.RPCError{Code: ipc.CodeInvalidParams,
			Message: "不支持的 configKey: " + p.ConfigKey +
				"（允许：maxReviewRounds、disabledStages；" +
				"severity/基线启用状态不可配置——那是模板资产，允许改就是绕过链）"}
	}

	if serr := project.Save(c.root, cfg); serr != nil {
		return nil, &ipc.RPCError{Code: ipc.CodeInternalError, Message: "写配置失败: " + serr.Error()}
	}

	// docs/03 §8：可配置项的变更必须留痕 config.changed。
	rev := c.bump()
	_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
		"type": string(ipc.EventConfigChanged), "revision": rev,
		"stageId": p.StageID, "key": p.ConfigKey,
		"oldValue": oldVal, "newValue": newVal, "actor": "user:local",
	})
	return map[string]any{
		"ok": true, "key": p.ConfigKey,
		"oldValue": oldVal, "newValue": newVal, "revision": rev,
	}, nil
}

// templateStatus 汇总模板冻结状态（docs/03 §8）。
func (c *core) templateStatus() map[string]any {
	var stages []*workflow.Stage
	for s := 1; s <= 10; s++ {
		if doc, err := workflow.Load(c.store, s); err == nil {
			stages = append(stages, doc)
		}
	}
	return project.TemplateSummary(c.projectConfig(), stages)
}

// selfEmitted 记录 Core 自己已经广播过的审查阶段（避免 store watcher 重复广播）。
//
// 为什么需要：Core 的 `review/submit` 与 MCP 的 `gameflow_review_submit`
// 都会写 `gameflow/reviews/...`。前者自己会广播事件，后者不会——
// store watcher 必须只补后者，否则会重复。
var selfEmitted sync.Map // stage(int) -> 最近一次广播的 review revision(int64)

// selfEmittedGate 记录 Core 已广播过的门禁报告（key = "<stage>/<gateRev>"）。
var selfEmittedGate sync.Map // string -> bool

// selfEmittedSignoff 记录 Core 最近为某 stage 广播 signoff.signed 的时刻。
// 用时间窗而非 revision 比较：账本文件与阶段文档的 revision 不同源。
var selfEmittedSignoff sync.Map // stage(int) -> time.Time

// watchStoreChanges 订阅 projectstore 的文档变更并转成 IPC 事件。
//
// 解决什么：MCP 工具（gameflow_review_submit 等）在独立进程里写文档，
// Core 收不到它的任何通知。结果是审查报告落盘了、阶段状态也推进了，
// 但 `review.completed` 事件从未发出——UI 不知道审查已完成（实测踩到）。
func (c *core) watchStoreChanges() {
	for ev := range c.store.Events() {
		docID := string(ev.DocID)
		switch {
		case strings.HasPrefix(docID, "gameflow/reviews/"):
			// 从 docId 解析 stage（gameflow/reviews/<stage>/r<n>.json）
			// 注意：split 后是 4 段（gameflow/reviews/1/r1.json），不是 5。
			// 早期写成 `< 5` 导致所有审查事件被跳过（实测踩到）。
			fields := strings.Split(docID, "/")
			if len(fields) < 4 {
				continue
			}
			stage, err := strconv.Atoi(fields[2])
			if err != nil {
				continue
			}
			// 读回报告拿 verdict（落盘后必可读）
			rep, rerr := projectstore.ReadDoc[*review.Report](c.store, ev.DocID)
			verdict := ""
			if rerr == nil && rep != nil {
				verdict = rep.Verdict
			}
			rev := c.bump()
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": string(ipc.EventReviewCompleted), "revision": rev,
				"stageId": stage, "verdict": verdict,
				"path":   strings.TrimPrefix(docID, "gameflow/"),
				"source": "mcp",
			})
		case strings.HasPrefix(docID, "gameflow/gates/"):
			// 门禁报告由 MCP 的 `gameflow_gate_run`（agent 自检）写入时，
			// Core 同样收不到通知——UI 会看不到"agent 自检结果"。
			// 这里补广播，与 reviews 同理。
			//
			// gameflow/gates/<stage>/<rev>.json → 4 段
			fields := strings.Split(docID, "/")
			if len(fields) < 4 {
				continue
			}
			stage, serr := strconv.Atoi(fields[2])
			if serr != nil {
				continue
			}
			// Core 自己的 gate/run 已广播过，跳过（同一门禁不报两次）。
			//
			// 判据用"该 gateRevision 已广播"的集合，而不是时间窗——
			// 门禁求值可能耗时数秒，时间窗会漏判（实测出现过重复广播）。
			gateRev := 0
			if v, verr := strconv.Atoi(strings.TrimSuffix(fields[3], ".json")); verr == nil {
				gateRev = v
			}
			if v, ok := selfEmittedGate.Load(fmt.Sprintf("%d/%d", stage, gateRev)); ok && v == true {
				continue
			}
			// 读回报告取结论
			overall := ""
			if rep, rerr := projectstore.ReadDoc[*gate.Report](c.store, ev.DocID); rerr == nil && rep != nil {
				overall = rep.Overall
			}
			rev := c.bump()
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": string(ipc.EventGateReported), "revision": rev,
				"stageId": stage, "overall": overall,
				"path": strings.TrimPrefix(docID, "gameflow/"), "source": "mcp",
			})

		case strings.HasPrefix(docID, "gameflow/evidence/"):
			// 视觉评分卡由 MCP 的 `gameflow_vision_submit` 写入。
			// Core 收不到通知 → 事件流里没有 vision.submitted/failed，
			// UI 看不到"视觉评审已完成/未通过"（实测踩到）。
			//
			// 路径：gameflow/evidence/stage-<n>/L2/<checkId>.json
			fields := strings.Split(docID, "/")
			if len(fields) < 5 || !strings.HasPrefix(fields[2], "stage-") {
				continue
			}
			stage, serr := strconv.Atoi(strings.TrimPrefix(fields[2], "stage-"))
			if serr != nil {
				continue
			}
			checkID := strings.TrimSuffix(fields[4], ".json")
			// Scorecard 不是 projectstore.Document（没实现 Revision），直接读文件。
			verdict := ""
			if b, rerr := os.ReadFile(filepath.Join(c.root, docID)); rerr == nil {
				var probe struct {
					Verdict string `json:"verdict"`
				}
				if json.Unmarshal(b, &probe) == nil {
					verdict = probe.Verdict
				}
			}
			rev := c.bump()
			typ := string(ipc.EventVisionSubmitted)
			if verdict == "fail" {
				typ = string(ipc.EventVisionFailed)
			}
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": typ, "revision": rev, "stageId": stage,
				"checkId": checkID, "verdict": verdict,
				"path": strings.TrimPrefix(docID, "gameflow/"), "source": "mcp",
			})

		case strings.HasPrefix(docID, "gameflow/signoffs/"):
			// 签署账本由 MCP 侧写入时同样需要广播。
			//
			// 注意：Core 自己的 `signoff/sign` **也**会写账本，因此也会触发这里。
			// 必须去重——早期漏了这步，导致人工签署时 `signoff.signed`
			// 被广播两次（实测在事件流里看到重复）。
			fields := strings.Split(docID, "/")
			// gameflow/signoffs/<stage>.jsonl → 3 段
			if len(fields) < 3 {
				continue
			}
			// agent 请求签署写的是 <stage>.requests.jsonl（append-only 请求记录）。
			// 它不是"已签署"，而是"我这边好了，请人来看"——必须单独广播，
			// 否则用户完全不知道 agent 在等他签字（实测：请求落盘了但界面无任何提示）。
			if strings.HasSuffix(fields[2], ".requests.jsonl") {
				stage, perr := strconv.Atoi(strings.TrimSuffix(fields[2], ".requests.jsonl"))
				if perr != nil {
					continue
				}
				rev := c.bump()
				_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
					"type": string(ipc.EventSignoffRequested), "revision": rev,
					"stageId": stage, "source": "mcp",
				})
				continue
			}
			stage, err := strconv.Atoi(strings.TrimSuffix(fields[2], ".jsonl"))
			if err != nil {
				continue
			}
			// 去重判据用"最近 2 秒内 Core 已为同一 stage 广播过"，
			// 而不是比较 revision 数值——账本文件的 revision 与阶段文档的
			// revision 不同源，数值比较不可靠（实测漏判导致重复广播）。
			if last, ok := selfEmittedSignoff.Load(stage); ok {
				if at, isTime := last.(time.Time); isTime && time.Since(at) < 2*time.Second {
					continue
				}
			}
			rev := c.bump()
			_ = c.srv.Notify(ipc.MethodEvent, map[string]any{
				"type": string(ipc.EventSignoffSigned), "revision": rev,
				"stageId": stage, "source": "mcp",
			})
		}
	}
}
