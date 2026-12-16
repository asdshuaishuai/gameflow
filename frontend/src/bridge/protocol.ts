/**
 * 与 Go Core 的 stdio NDJSON 契约的 TypeScript 镜像（docs/02 §2.3）。
 *
 * 与 internal/ipc、internal/workflow、internal/gate、internal/review、internal/signoff
 * 保持字段一致；两侧任何改动都要同步。
 */

export const PROTOCOL_VERSION = 1;

export const METHODS = {
  hello: "core/hello",
  command: "core/command",
  stateGet: "core/state/get",
  event: "core/event",
  state: "core/state",
} as const;

export interface RpcError {
  code: number;
  message: string;
  data?: unknown;
}

export interface Frame {
  jsonrpc: string;
  id?: number;
  method?: string;
  params?: unknown;
  result?: unknown;
  error?: RpcError;
  /** 事件序号，仅 Core → 壳 的通知使用，单调递增。 */
  seq?: number;
}

// —— agent 与能力（与 internal/acpclient/domain 一致）——

export interface AgentInfo {
  id: string;
  name: string;
  title: string;
  version: string;
}

export interface AgentCapabilities {
  promptImage: boolean;
  loadSession: boolean;
  mcpHttp: boolean;
  mcpSse: boolean;
  sessionResume: boolean;
  sessionClose: boolean;
  sessionList: boolean;
  sessionDelete: boolean;
  sessionSystemPrompt: boolean;
  sessionConfigOptions: boolean;
  authMethods: unknown[];
}

export interface AgentState {
  id: string;
  info: AgentInfo;
  capabilities: AgentCapabilities;
}

export interface CoreEvent {
  type: string;
  revision?: number;
  [key: string]: unknown;
}

// —— 阶段状态机（与 internal/workflow 一致）——

export type StageStatus =
  | "idle"
  | "running"
  | "gatable"
  | "reviewing"
  | "signable"
  | "signed"
  | "halted";

export const STAGE_STATUS_LABEL: Record<StageStatus, string> = {
  idle: "待开始",
  running: "运行中",
  gatable: "待门禁",
  reviewing: "审查中",
  signable: "待签署",
  signed: "已签署",
  halted: "已阻塞",
};

/** 状态图标（三重编码之一，docs/05 §4.1）。 */
export const STAGE_STATUS_ICON: Record<StageStatus, string> = {
  idle: "○",
  running: "●",
  gatable: "◑",
  reviewing: "◎",
  signable: "✋",
  signed: "✓",
  halted: "✗",
};

export const STAGE_STATUS_TONE: Record<StageStatus, string> = {
  idle: "muted",
  running: "blue",
  gatable: "muted",
  reviewing: "purple",
  signable: "amber",
  signed: "green",
  halted: "red",
};

export interface StageFlags {
  stale: boolean;
  paused: boolean;
  needsHuman: boolean;
}

export interface SessionRef {
  agent: string;
  nativeSessionId: string;
}

export interface Stage {
  schemaVersion: number;
  id: number;
  name: string;
  revision: number;
  status: StageStatus;
  flags: StageFlags;
  rounds: { production: number; review: number };
  sessions: { producer?: SessionRef; reviewer?: SessionRef; vision?: SessionRef };
  currentGate?: { revision: number; overall: string; path: string } | null;
  currentReview?: { round: number; verdict: string; path: string } | null;
  signoff?: {
    signedAt: string;
    gateRevision: number;
    baselineHash: string;
    signedBy?: string;
    acknowledgedWarnings?: string[];
  } | null;
  haltedReason: string;
  usage: { inputTokens: number; outputTokens: number; costUsd: number | null; runMs: number };
  updatedAt: string;
}

export interface StageEventRecord {
  type: string;
  transition?: string;
  from?: StageStatus;
  to?: StageStatus;
  event?: string;
  cause?: string;
  reason?: string;
  extra?: Record<string, unknown>;
}

export interface ApplyResult {
  applied: boolean;
  ignored: boolean;
  rejected: boolean;
  transition?: string;
  from: StageStatus;
  to: StageStatus;
  reason?: string;
  allowedEvents?: string[];
  events: StageEventRecord[];
}

export interface GateFacts {
  overall: string;
  revision?: number;
  path?: string;
}

export interface ReviewFacts {
  verdict: string;
  path?: string;
}

/** 驱动状态机的事件（与 workflow.Event 一致）。 */
export type StageEvent =
  | "START"
  | "AGENT_END"
  | "CANCEL"
  | "PAUSE"
  | "RESUME"
  | "EVALUATE"
  | "REVIEW_END"
  | "SIGN"
  | "REDO"
  | "REOPEN"
  | "UPSTREAM_CHANGE";

export interface StageApplyFacts {
  stopReason?: string;
  gate?: GateFacts;
  review?: ReviewFacts;
  hasSignPermission?: boolean;
  warningsAcknowledged?: boolean;
  noGateAcknowledged?: boolean;
  reopenConfirmed?: boolean;
  upstreamAffects?: boolean;
  maxReviewRounds?: number;
  cause?: string;
  requestId?: string;
}

// —— 门禁报告（与 internal/gate 一致）——

export interface GateEvidence {
  kind: string;
  label: string;
  value?: unknown;
  path?: string;
}

export interface GateCheckResult {
  checkId: string;
  layer: number;
  title: string;
  severity: "blocking" | "warning";
  status: "pass" | "fail" | "error";
  detail: string;
  evidence?: GateEvidence[];
  durationMs: number;
}

export interface GateLayer {
  status: string; // pass | fail | error | skipped | not_applicable | pending
  checks?: GateCheckResult[];
  reason?: string;
}

export interface GateReport {
  schemaVersion: number;
  stage: number;
  revision: number;
  gateRevision: number;
  evaluatedAt: string;
  layers: Record<string, GateLayer>;
  overall: string; // pass | fail | error | not_applicable
  blocking: string[];
  warnings: string[];
  dependsOnFiles?: string[];
  reason?: string;
}

// —— 审查与签署（与 internal/review、internal/signoff 一致）——

export interface ReviewScore {
  score: number;
  notes: string;
}

export interface ReviewIssue {
  id: string;
  severity: "P0" | "P1" | "P2";
  title: string;
  evidence: string;
  suggestion: string;
}

export interface ReviewReport {
  schemaVersion: number;
  revision: number;
  stage: number;
  round: number;
  verdict: "pass" | "fail";
  dimensions: Record<string, ReviewScore>;
  issues: ReviewIssue[];
  summary: string;
  warnings?: string[];
}

export type SignoffRecordType = "signed" | "revoked" | "reopened" | "reconfirmed";

export interface SignoffRecord {
  type: SignoffRecordType;
  at: string;
  by?: string;
  gateRevision?: number;
  baselineHash?: string;
  acknowledgedWarnings?: string[];
  comment?: string;
  reason?: "upstream_changed" | "integrity_check_failed";
  upstream?: number;
  detail?: string;
  previousSignedAt?: string;
}

// —— 影响分析（与 internal/impact 一致）——

export interface AffectedStage {
  stage: number;
  kind: "own_output_changed" | "upstream_changed";
  upstream?: number;
  signed: boolean;
  reason: string;
}

export interface AffectedCheck {
  stage: number;
  checkId: string;
  because: string;
}

export interface ImpactAnalysis {
  changedFiles: string[];
  affectedStages: AffectedStage[];
  affectedChecks: AffectedCheck[];
  unattributedFiles?: string[];
}

// —— 会话与对话流（与 internal/acpclient/domain 一致）——

export interface ToolCallSnapshot {
  id: string;
  title: string;
  kind: string;
  status: string;
}

export interface PermissionOption {
  id: string;
  name: string;
  kind: string; // allow_once | allow_always | reject_once | reject_always
}

/** agent.event 事件载荷里的领域事件。 */
export interface ReviewRequestResult {
  reviewing: boolean;
  round: number;
  transition?: string;
}

// —— 画布（与 internal/canvas 一致）——

export type CanvasNodeType = "image" | "media" | "shot" | "note" | "param" | "doc" | "frame_seq";

export interface CanvasNode {
  id: string;
  type: CanvasNodeType;
  title: string;
  ref?: string;
  recipe?: string;
  text?: string;
  upstream?: string[];
  tags?: string[];
  meta?: Record<string, unknown>;
}

export interface CanvasEdge {
  id: string;
  from: string;
  to: string;
  label?: string;
}

export interface CanvasBoard {
  schemaVersion: number;
  revision: number;
  id: string;
  title: string;
  nodes: CanvasNode[];
  edges: CanvasEdge[];
}

export interface CanvasLayoutNode {
  x: number;
  y: number;
  width?: number;
  height?: number;
}

export interface CanvasLayout {
  schemaVersion: number;
  revision: number;
  boardId: string;
  nodes: Record<string, CanvasLayoutNode>;
  viewport: { x: number; y: number; zoom: number };
}

export interface StaleNode {
  nodeId: string;
  title: string;
  changed: string[];
  detail?: string;
}

export interface CanvasCombined {
  board: CanvasBoard;
  layout: CanvasLayout;
  stale?: StaleNode[];
  missingRefs?: string[];
  problems?: string[];
}

// —— 导演台时间线（与 internal/director 一致）——

export type DirectorTrackKind = "camera" | "actor" | "audio";

export interface DirectorClip {
  id: string;
  start: number;
  end: number;
  shotId?: string;
  ref?: string;
  props?: Record<string, unknown>;
}

export interface DirectorTrack {
  id: string;
  kind: DirectorTrackKind;
  clips: DirectorClip[];
}

export interface DirectorTimeline {
  schemaVersion: number;
  revision: number;
  id: string;
  title: string;
  fps: number;
  duration: number;
  resolution: { w: number; h: number };
  tracks: DirectorTrack[];
}

export interface TimelineArtifact {
  timeline: DirectorTimeline;
  path: string;
  problems: string[];
  animFrames: Record<string, number>;
}

/** 阶段 8 的动画配置表 + QC（供帧动画查看器使用）。 */
export interface AnimationArtifact {
  config: unknown;
  qc: Record<string, number> | null;
  path: string;
}

/** 会话健康状态（断线恢复用）。 */
export interface SessionHealth {
  stage: number;
  role: SessionRole;
  agent: string;
  nativeSessionId?: string;
  live: boolean;
  resumable: boolean;
}

/** 引擎能力描述（docs/02 §4.4）。 */
export interface EngineDescription {
  id: string;
  name: string;
  support: "priority" | "deferred";
  version: string;
  canScaffold: boolean;
  canBuild: boolean;
  canDevServer: boolean;
  canReplay: boolean;
  canCapture: boolean;
  projectFiles: string[];
}

/** 引擎统一结果（构建/脚手架）。 */
export interface EngineResult {
  engine: string;
  ok: boolean;
  exitCode: number;
  diagnostics?: { severity: string; message: string; file?: string; line?: number }[];
  evidence?: { path: string; kind: string }[];
  durationMs: number;
  command?: string[];
  output?: string;
}

/** 运行到里程碑的结果。 */
export interface MilestoneResult {
  target: number;
  mode: string;
  stopped: boolean;
  reason: string;
  message: string;
  nextAction?: string;
  advanced: number;
  elapsedSec?: number;
  trace?: Record<string, unknown>[];
}

/** 阶段诊断（回答"为什么动不了"）。 */
export interface StageDiagnosisReport {
  stage: number;
  name: string;
  status: string;
  blocked: boolean;
  findings: {
    code: string;
    severity: "blocker" | "warning" | "info";
    summary: string;
    detail?: string;
    nextAction?: string;
  }[];
  nextStep?: string;
}

/** 人工提交视觉评分卡的结果。 */
export interface VisionSubmitResult {
  path: string;
  checkId: string;
  verdict: "pass" | "fail";
  computed: string;
  by: string;
}

export interface StageUsage {
  stage: number;
  name?: string;
  inputTokens: number;
  outputTokens: number;
  costUsd: number | null;
  runMs: number;
}

export interface UsageSummary {
  stages: StageUsage[];
  total: { inputTokens: number; outputTokens: number; costUsd: number | null };
}

export interface ReviseResult {
  transition: string;
  stage: Stage | null;
  feedback: string;
  sent: boolean;
  hint?: string;
}

export interface AgentEventPayload {
  type: string; // agent_message_chunk | agent_thought_chunk | tool_call | tool_call_update | plan | usage_update | notice
  text?: string;
  messageId?: string;
  toolCall?: ToolCallSnapshot;
  plan?: Array<{ content: string; priority: string; status: string }>;
  used?: number;
  size?: number;
}

export interface SessionOpenedPayload {
  type: "session.opened";
  stageId: number;
  agentId: string;
  sessionId: string;
}

export interface PermissionPayload {
  type: "agent.permission";
  requestId: number;
  agentId: string;
  title: string;
  options: PermissionOption[];
  toolCall?: ToolCallSnapshot;
}

export interface TurnPayload {
  type: "agent.turn";
  stageId: number;
  stopReason: string;
}

// —— 命令 ——

export type CoreCommand =
  | { type: "ping" }
  | { type: "agent/connect"; id: string; command: string[]; dir?: string; env?: string[] }
  | { type: "agent/disconnect"; id: string }
  | { type: "stage/create"; stageId: number; name: string; requestId?: string }
  | ({ type: "stage/apply"; stageId: number; event: StageEvent } & StageApplyFacts)
  | { type: "stage/get"; stageId: number }
  | { type: "gate/run"; stageId: number; requestId?: string }
  | { type: "gate/get"; stageId: number }
  | { type: "review/submit"; stageId: number; report: ReviewReport; requestId?: string }
  | { type: "review/get"; stageId: number }
  | { type: "signoff/sign"; stageId: number; acknowledgedWarnings: string[]; comment?: string }
  | { type: "signoff/get"; stageId: number }
  | { type: "impact/analyze"; changedFiles?: string[] }
  | { type: "session/open"; stageId: number; agentId: string; role?: SessionRole }
  | { type: "session/prompt"; stageId: number; text: string; role?: SessionRole }
  | { type: "session/cancel"; stageId: number; role?: SessionRole }
  | { type: "session/permission/respond"; permissionId: number; optionId?: string }
  | { type: "session/recover"; stageId: number; role?: SessionRole; agentId?: string }
  | { type: "session/status" }
  | {
      type: "config/set";
      configKey: "maxReviewRounds" | "disabledStages";
      intValue?: number;
      intList?: number[];
      stageId?: number;
    }
  | {
      type: "session/set-config";
      stageId: number;
      role?: SessionRole;
      optionId: string;
      valueId?: string;
      boolValue?: boolean;
    }
  | { type: "project/init"; name?: string }
  | { type: "review/request"; stageId: number; agentId?: string; role?: SessionRole }
  | { type: "revise/request"; stageId: number; text?: string; agentId?: string }
  | { type: "usage/summary" }
  | { type: "artifacts/animation" }
  | { type: "artifacts/canvas"; boardId?: string }
  | { type: "artifacts/timeline"; timelineId?: string }
  | { type: "stage/diagnose"; stageId: number }
  | { type: "stage/diagnose/all" }
  | { type: "engine/list" }
  | { type: "engine/scaffold"; engineId?: string; engineVersion?: string; template?: string }
  | { type: "engine/build"; engineId?: string }
  | { type: "engine/diagnostics"; engineId?: string }
  | {
      type: "run/milestone";
      targetStage: number;
      mode?: string;
      maxStages?: number;
      maxDurationSec?: number;
      maxCostUsd?: number;
    }
  | { type: "vision/request"; stageId: number; agentId?: string; checkId?: string }
  | {
      type: "vision/submit";
      stageId: number;
      checkId: string;
      subject?: string;
      by?: string;
      dimensions: Record<string, number>;
      anomalies?: { region: string; description: string; severity: string }[];
    };

/** 会话角色（docs/03 §7.1）：产出者与审查者必须分离。 */
export type SessionRole = "producer" | "reviewer";

export interface StateSnapshot {
  revision: number;
  projectRoot: string;
  agents: AgentState[];
  stages?: Stage[];
}

export interface HelloResult {
  protocolVersion: number;
  coreVersion: string;
  projectRoot: string;
  /**
   * agent 侧 MCP 工具的可用性。
   *
   * 缺失时 agent 依然能连上、能对话，但拿不到 gameflow_* 工具——
   * 表现为"agent 很努力但阶段推不动"。UI 必须显著提示，不能静默。
   */
  agentTools?: {
    configured: boolean;
    path?: string;
    hint?: string;
  };
  capabilities: string[];
  revision: number;
}

export interface ConnectAgentResult {
  agent: AgentState;
  revision: number;
}

export interface GateRunResult {
  report: GateReport;
  gateRevision: number;
  path: string;
  revision: number;
  staleCleared: boolean;
  rechecked: boolean;
  stage: Stage | null;
}

export interface SignoffResult {
  stage: Stage;
  result: ApplyResult;
  signoff: SignoffRecord;
}

/** agent 主动请求签署的记录（gameflow_signoff_request）。 */
export interface SignoffRequestRecord {
  stage: number;
  at: string;
  by: string;
  summary?: string;
  gateRevision?: number;
  warnings?: string[];
}

export interface SignoffLedger {
  records: SignoffRecord[];
  effective: boolean;
  last?: SignoffRecord | null;
  signoffRequest?: SignoffRequestRecord | null;
}

export interface ProjectInitResult {
  projectRoot: string;
  configPath: string;
  createdStages: number[];
  existingStages: number[];
}

export interface ImpactResult {
  analysis: ImpactAnalysis;
  transitions: Array<{ stage: number; transition: string; status: StageStatus; kind: string }>;
  revision: number;
}

/** 能力矩阵的展示项：UI 只按能力位降级，不猜协议。 */
export interface CapabilityRow {
  key: keyof AgentCapabilities;
  label: string;
  impact: string;
}

export const CAPABILITY_ROWS: CapabilityRow[] = [
  { key: "promptImage", label: "图像输入", impact: "“附加截图”按钮不可用" },
  { key: "sessionResume", label: "会话恢复", impact: "中断后只能新开会话" },
  { key: "mcpHttp", label: "MCP HTTP", impact: "工具桥退化为 stdio" },
  { key: "sessionConfigOptions", label: "配置项", impact: "不显示模式/模型选择器" },
  { key: "loadSession", label: "历史加载", impact: "无法回放历史会话" },
  { key: "sessionClose", label: "会话关闭", impact: "关闭会话时可能残留服务端资源" },
];

// —— 阶段元数据（docs/03 §1.1、§1.2）——

export interface StageMeta {
  id: number;
  name: string;
  deps: number[];
}

export const STAGES: StageMeta[] = [
  { id: 1, name: "立项与选型", deps: [] },
  { id: 2, name: "剧情与世界观", deps: [1] },
  { id: 3, name: "玩法设计", deps: [2] },
  { id: 4, name: "数值设计", deps: [3] },
  { id: 5, name: "关卡设计", deps: [4] },
  { id: 6, name: "人物设计", deps: [3] },
  { id: 7, name: "AI 素材生成", deps: [6] },
  { id: 8, name: "抽帧动画", deps: [7] },
  { id: 9, name: "骨架搭建", deps: [5, 8] },
  { id: 10, name: "Demo 验收", deps: [9] },
];

export interface Milestone {
  id: string;
  title: string;
  stages: number[];
}

export const MILESTONES: Milestone[] = [
  { id: "M0", title: "立项", stages: [1, 2] },
  { id: "M1", title: "玩法灰盒", stages: [3] },
  { id: "M2", title: "垂直切片", stages: [4, 6, 5] },
  { id: "M3", title: "素材就绪", stages: [7, 8] },
  { id: "M4", title: "Demo 集成", stages: [9, 10] },
];

export function stageMeta(id: number): StageMeta | undefined {
  return STAGES.find((s) => s.id === id);
}
