// Package contract 是 Core 命令的**单一事实来源**（single source of truth）。
//
// 背景：命令契约此前散在三处——前端 TS 联合类型、Go 的 commandParams 大结构体、
// 用户手册命令表。三者靠人工维护的镜像对齐（有两个测试做比对），
// 但镜像本身会漂移（前几轮在事件类型、磁盘路径、MCP 工具清单上都踩过）。
//
// 这里的规格表可以**导出**成机器可读 JSON（`gameflow-core --dump-contract`），
// 外部集成方（非 TS/Go）能据此校验；测试则用它核对实现与文档。
package contract

// Field 是命令的一个参数。
type Field struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // string | int | bool | object | array | float
	Required bool   `json:"required,omitempty"`
	Desc     string `json:"desc,omitempty"`
}

// Command 是一条 Core 命令的规格。
type Command struct {
	Name   string  `json:"name"`
	Group  string  `json:"group"`
	Desc   string  `json:"desc"`
	Fields []Field `json:"fields,omitempty"`
	// Returns 是返回载荷的简短描述（不做完整 schema，避免过度设计）。
	Returns string `json:"returns,omitempty"`
	// Writes 标记该命令是否会改动磁盘状态（供 UI 判断是否需要确认）。
	Writes bool `json:"writes,omitempty"`
}

// Commands 是全部 Core 命令（与 cmd/gameflow-core/main.go 的 dispatch 一一对应）。
//
// 维护约定：新增命令时必须同时在此登记——有测试 `TestContractCoversDispatch`
// 从源码提取 case 分支做双向比对，漏登记或登记了不存在的命令都会失败。
var Commands = []Command{
	// —— 协议与状态 ——
	{Name: "core/hello", Group: "protocol", Desc: "握手：返回版本、构建信息、能力清单",
		Fields:  []Field{{Name: "protocolVersion", Type: "int"}},
		Returns: "protocolVersion, coreVersion, build, capabilities, projectRoot"},
	{Name: "core/state/get", Group: "protocol", Desc: "读全项目状态快照",
		Returns: "revision, stages[], agents[]"},
	{Name: "ping", Group: "protocol", Desc: "连通性探测", Returns: "pong"},

	// —— 项目 ——
	{Name: "project/init", Group: "project", Desc: "初始化项目（配置 + 十阶段文档 + AGENTS.md）", Writes: true,
		Fields:  []Field{{Name: "name", Type: "string"}},
		Returns: "createdStages[], existingStages[], createdFiles[], skippedFiles[]"},

	{Name: "config/set", Group: "project", Desc: "调整规范允许的可配置项（maxReviewRounds / disabledStages）", Writes: true,
		Fields: []Field{
			{Name: "configKey", Type: "string", Required: true, Desc: "maxReviewRounds | disabledStages"},
			{Name: "intValue", Type: "int", Desc: "maxReviewRounds 的新值"},
			{Name: "intList", Type: "array", Desc: "disabledStages 的阶段号列表"},
			{Name: "stageId", Type: "int", Desc: "指定阶段时做阶段级守卫（未进 reviewing 才能改）"},
		},
		Returns: "ok, key, oldValue, newValue, revision"},

	// —— 阶段 ——
	{Name: "stage/create", Group: "stage", Desc: "建阶段文档", Writes: true,
		Fields: []Field{{Name: "stageId", Type: "int", Required: true}, {Name: "name", Type: "string"}}},
	{Name: "stage/get", Group: "stage", Desc: "读单个阶段",
		Fields: []Field{{Name: "stageId", Type: "int", Required: true}}, Returns: "stage"},
	{Name: "stage/apply", Group: "stage", Desc: "驱动状态机（原始事件）", Writes: true,
		Fields: []Field{
			{Name: "stageId", Type: "int", Required: true},
			{Name: "event", Type: "string", Required: true, Desc: "START|AGENT_END|EVALUATE|REVIEW_END|SIGN|CANCEL|PAUSE|RESUME|REDO|REOPEN|UPSTREAM_CHANGE"},
			{Name: "requestId", Type: "string", Desc: "幂等键"},
		},
		Returns: "result{transition,from,to,applied}, stage"},
	{Name: "stage/diagnose", Group: "stage", Desc: "诊断阶段为何推不动（只读、穷举）",
		Fields:  []Field{{Name: "stageId", Type: "int", Required: true}},
		Returns: "stage, name, status, blocked, findings[], nextStep"},
	{Name: "stage/diagnose/all", Group: "stage", Desc: "诊断全流水线", Returns: "stages[]"},

	// —— 门禁 ——
	{Name: "gate/run", Group: "gate", Desc: "求值门禁；gatable 阶段会自动推进", Writes: true,
		Fields:  []Field{{Name: "stageId", Type: "int", Required: true}, {Name: "requestId", Type: "string"}},
		Returns: "report{overall,layers,blocking}, gateRevision, advanced"},
	{Name: "gate/get", Group: "gate", Desc: "读最近一次门禁报告",
		Fields: []Field{{Name: "stageId", Type: "int", Required: true}}, Returns: "report"},

	// —— 审查 ——
	{Name: "review/request", Group: "review", Desc: "发起独立审查会话", Writes: true,
		Fields:  []Field{{Name: "stageId", Type: "int", Required: true}, {Name: "agentId", Type: "string"}},
		Returns: "reviewing, stillWaiting, autoRevise"},
	{Name: "review/submit", Group: "review", Desc: "提交结构化审查报告", Writes: true,
		Fields: []Field{
			{Name: "stageId", Type: "int", Required: true},
			{Name: "report", Type: "object", Required: true, Desc: "dimensions{name:{score,notes}}, issues[], warnings[], summary"},
			{Name: "requestId", Type: "string"},
		},
		Returns: "report, result{transition}, stage"},
	{Name: "review/get", Group: "review", Desc: "读最近一次审查报告",
		Fields: []Field{{Name: "stageId", Type: "int", Required: true}}, Returns: "report"},
	{Name: "revise/request", Group: "review", Desc: "带意见让产出者返工（signable→T13 / halted→T2）", Writes: true,
		Fields:  []Field{{Name: "stageId", Type: "int", Required: true}, {Name: "text", Type: "string"}, {Name: "agentId", Type: "string"}},
		Returns: "transition, sent, feedback"},

	// —— 签署 ——
	{Name: "signoff/sign", Group: "signoff", Desc: "签署（canSign 五条件全满足 + 逐条确认警告）", Writes: true,
		Fields: []Field{
			{Name: "stageId", Type: "int", Required: true},
			{Name: "acknowledgedWarnings", Type: "array", Desc: "必须逐条列出，不能一键全确认"},
			{Name: "comment", Type: "string"},
		},
		Returns: "record, result"},
	{Name: "signoff/get", Group: "signoff", Desc: "读签署账本与待签请求",
		Fields:  []Field{{Name: "stageId", Type: "int", Required: true}},
		Returns: "records[], effective, last, signoffRequest"},

	// —— 视觉 ——
	{Name: "vision/request", Group: "vision", Desc: "发起独立视觉评审会话（需 agent 支持图像）", Writes: true,
		Fields:  []Field{{Name: "stageId", Type: "int", Required: true}, {Name: "agentId", Type: "string"}, {Name: "checkId", Type: "string"}},
		Returns: "checkIds[], submitted[], stillWaiting"},
	{Name: "vision/submit", Group: "vision", Desc: "人工提交 L2 视觉评分卡（agent 不可用时的兜底）", Writes: true,
		Fields: []Field{
			{Name: "stageId", Type: "int", Required: true},
			{Name: "checkId", Type: "string", Required: true},
			{Name: "dimensions", Type: "object", Required: true, Desc: "维度名 → 0..3"},
			{Name: "anomalies", Type: "array", Desc: "{region,description,severity(P0|P1|P2)}"},
			{Name: "by", Type: "string", Desc: "默认 human:local"},
		},
		Returns: "path, verdict, computed, by"},

	// —— 会话与 agent ——
	{Name: "agent/connect", Group: "agent", Desc: "连接 ACP agent", Writes: true,
		Fields:  []Field{{Name: "id", Type: "string", Required: true}, {Name: "command", Type: "array", Required: true}},
		Returns: "agent{info,capabilities}"},
	{Name: "agent/disconnect", Group: "agent", Desc: "断开 agent", Writes: true,
		Fields: []Field{{Name: "id", Type: "string", Required: true}}},
	{Name: "session/open", Group: "session", Desc: "建会话并记录到阶段文档", Writes: true,
		Fields: []Field{
			{Name: "stageId", Type: "int", Required: true},
			{Name: "agentId", Type: "string"},
			{Name: "role", Type: "string", Desc: "producer|reviewer|vision"},
		},
		Returns: "sessionId, reused, role"},
	{Name: "session/prompt", Group: "session", Desc: "发一轮（异步，不阻塞命令队列）", Writes: true,
		Fields:  []Field{{Name: "stageId", Type: "int", Required: true}, {Name: "text", Type: "string", Required: true}, {Name: "role", Type: "string"}},
		Returns: "started"},
	{Name: "session/cancel", Group: "session", Desc: "取消当前回合",
		Fields: []Field{{Name: "stageId", Type: "int", Required: true}, {Name: "role", Type: "string"}}},
	{Name: "session/recover", Group: "session", Desc: "续接原会话（断线恢复）", Writes: true,
		Fields:  []Field{{Name: "stageId", Type: "int", Required: true}, {Name: "role", Type: "string"}, {Name: "agentId", Type: "string"}},
		Returns: "recovered, sessionId, reason"},
	{Name: "session/status", Group: "session", Desc: "会话健康状况", Returns: "sessions[]"},
	{Name: "session/set-config", Group: "session", Desc: "设置会话配置（模式/模型/推理等级）", Writes: true,
		Fields: []Field{
			{Name: "stageId", Type: "int", Required: true},
			{Name: "role", Type: "string"},
			{Name: "optionId", Type: "string", Required: true},
			{Name: "valueId", Type: "string"},
			{Name: "boolValue", Type: "bool"},
		},
		Returns: "ok, optionId, valueId"},
	{Name: "session/permission/respond", Group: "session", Desc: "应答 agent 的权限请求", Writes: true,
		Fields: []Field{{Name: "permissionId", Type: "int", Required: true}, {Name: "optionId", Type: "string"}}},

	// —— 编排 ——
	{Name: "run/milestone", Group: "orchestrate", Desc: "运行到里程碑（遇签署/需人裁决/预算耗尽即停）", Writes: true,
		Fields: []Field{
			{Name: "targetStage", Type: "int", Required: true},
			{Name: "mode", Type: "string"},
			{Name: "maxStages", Type: "int"},
			{Name: "maxDurationSec", Type: "int"},
			{Name: "maxCostUsd", Type: "float"},
		},
		Returns: "stopped, reason, message, nextAction, advanced, trace[]"},

	// —— 引擎 ——
	{Name: "engine/list", Group: "engine", Desc: "引擎能力矩阵", Returns: "engines[]"},
	{Name: "engine/scaffold", Group: "engine", Desc: "脚手架引擎工程", Writes: true,
		Fields: []Field{{Name: "engineId", Type: "string"}, {Name: "engineVersion", Type: "string"}, {Name: "template", Type: "string"}}},
	{Name: "engine/build", Group: "engine", Desc: "构建引擎工程",
		Fields: []Field{{Name: "engineId", Type: "string"}}, Returns: "engine, ok, exitCode, diagnostics[], durationMs"},
	{Name: "engine/diagnostics", Group: "engine", Desc: "引擎工程诊断",
		Fields: []Field{{Name: "engineId", Type: "string"}}, Returns: "engine, diagnostics[]"},

	// —— 产物与影响 ——
	{Name: "artifacts/animation", Group: "artifacts", Desc: "阶段 8 动画配置 + QC", Returns: "config, qc, path"},
	{Name: "artifacts/canvas", Group: "artifacts", Desc: "画板语义 + 布局 + 诊断",
		Fields: []Field{{Name: "boardId", Type: "string"}}, Returns: "board, layout, stale[], missingRefs[]"},
	{Name: "artifacts/timeline", Group: "artifacts", Desc: "导演台时间线",
		Fields: []Field{{Name: "timelineId", Type: "string"}}, Returns: "timeline, problems[], animFrames"},
	{Name: "impact/analyze", Group: "impact", Desc: "影响分析（产出变更 → 撤销签署 / 标记下游 stale）", Writes: true,
		Returns: "affected[], revoked[], staleMarked[]"},

	// —— 用量 ——
	{Name: "usage/summary", Group: "usage", Desc: "按阶段汇总 token 与费用（不估算）", Returns: "stages[], total"},
}

// Groups 返回全部命令分组（用于文档渲染）。
func Groups() []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range Commands {
		if !seen[c.Group] {
			seen[c.Group] = true
			out = append(out, c.Group)
		}
	}
	return out
}

// Names 返回全部命令名（供测试与文档核对）。
func Names() []string {
	out := make([]string, 0, len(Commands))
	for _, c := range Commands {
		out = append(out, c.Name)
	}
	return out
}
