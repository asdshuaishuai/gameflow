import {
  METHODS,
  type AnimationArtifact,
  type CanvasCombined,
  type TimelineArtifact,
  type VisionSubmitResult,
  type StageDiagnosisReport,
  type SessionHealth,
  type SessionRole,
  type EngineDescription,
  type EngineResult,
  type MilestoneResult,
  PROTOCOL_VERSION,
  type ApplyResult,
  type ConnectAgentResult,
  type CoreCommand,
  type CoreEvent,
  type Frame,
  type GateReport,
  type GateRunResult,
  type HelloResult,
  type ImpactResult,
  type ProjectInitResult,
  type ReviewReport,
  type ReviewRequestResult,
  type ReviseResult,
  type UsageSummary,
  type RpcError,
  type SignoffLedger,
  type SignoffResult,
  type Stage,
  type StageApplyFacts,
  type StageEvent,
  type StateSnapshot,
} from "./protocol";
import type { Transport } from "./transport";

export class RpcErrorException extends Error {
  constructor(readonly rpc: RpcError) {
    super(`[${rpc.code}] ${rpc.message}`);
    this.name = "RpcErrorException";
  }
}

interface Pending {
  resolve: (v: unknown) => void;
  reject: (e: unknown) => void;
  timer: ReturnType<typeof setTimeout>;
}

export interface CoreClientOptions {
  timeoutMs?: number;
  /** 收到乱序/缺口事件时的回调（断线补偿用，M0 只记录）。 */
  onSeqGap?: (expected: number, got: number) => void;
}

/**
 * CoreClient 负责 JSON-RPC 关联、事件分发与序号追踪。
 *
 * 它**不做业务判断**：能力降级、阶段状态都由 UI/上层决定（docs/02 §3.1）。
 */
export class CoreClient {
  private nextId = 1;
  private pending = new Map<number, Pending>();
  private listeners = new Set<(e: CoreEvent) => void>();
  private unsub: () => void;
  private closed = false;
  private timeoutMs: number;

  /** 已收到的最大事件序号；用于重连补偿。 */
  lastSeq = 0;

  /** 传输断开的原因（未断开时为 undefined）。 */
  closedReason: string | undefined;

  /** 是否已断开（断开后所有请求立即失败，不再傻等超时）。 */
  get isClosed(): boolean {
    return this.closedReason !== undefined;
  }

  /** 订阅断开事件（UI 据此显示"核心已断开"并禁用操作）。 */
  onClosed(cb: (reason?: string) => void): () => void {
    this.closeListeners.add(cb);
    if (this.closedReason !== undefined) cb(this.closedReason);
    return () => this.closeListeners.delete(cb);
  }

  private closeListeners = new Set<(reason?: string) => void>();
  private unsubClose: (() => void) | undefined;

  constructor(
    private transport: Transport,
    private opts: CoreClientOptions = {},
  ) {
    this.timeoutMs = opts.timeoutMs ?? 15_000;
    this.unsub = transport.onLine((line) => this.handleLine(line));
    // 传输层断开（Core 进程退出 / 桥接断）必须立即反映：
    // 否则请求全部静默超时，界面停在最后一帧，用户以为系统在忙。
    this.unsubClose = transport.onClose?.((reason) => this.markClosed(reason));
  }

  /** 标记连接已断开：拒绝全部在途请求，并通知订阅者。 */
  markClosed(reason?: string): void {
    if (this.closedReason !== undefined) return; // 幂等
    this.closedReason = reason ?? "核心已断开";
    const msg = this.closedReason;
    for (const [id, p] of this.pending) {
      clearTimeout(p.timer);
      this.pending.delete(id);
      p.reject(new RpcErrorException({ code: -32000, message: msg }));
    }
    for (const cb of this.closeListeners) {
      try {
        cb(msg);
      } catch {
        // 订阅者异常不影响其他订阅者
      }
    }
  }

  async hello(projectRoot = "."): Promise<HelloResult> {
    return this.request<HelloResult>(METHODS.hello, {
      protocolVersion: PROTOCOL_VERSION,
      projectRoot,
    });
  }

  async stateGet(): Promise<StateSnapshot> {
    return this.request<StateSnapshot>(METHODS.stateGet, {});
  }

  async command<T = unknown>(cmd: CoreCommand): Promise<T> {
    return this.request<T>(METHODS.command, cmd);
  }

  // —— 便捷方法（UI 只用这些，不拼命令字面量）——

  connectAgent(id: string, command: string[], dir?: string): Promise<ConnectAgentResult> {
    return this.command<ConnectAgentResult>({ type: "agent/connect", id, command, dir });
  }

  disconnectAgent(id: string): Promise<unknown> {
    return this.command({ type: "agent/disconnect", id });
  }

  createStage(stageId: number, name: string): Promise<{ stage: Stage }> {
    return this.command<{ stage: Stage }>({ type: "stage/create", stageId, name });
  }

  getStage(stageId: number): Promise<{ stage: Stage }> {
    return this.command<{ stage: Stage }>({ type: "stage/get", stageId });
  }

  applyStage(
    stageId: number,
    event: StageEvent,
    facts: StageApplyFacts = {},
  ): Promise<{ result: ApplyResult; stage: Stage | null }> {
    return this.command<{ result: ApplyResult; stage: Stage | null }>({
      type: "stage/apply",
      stageId,
      event,
      ...facts,
    });
  }

  runGate(stageId: number): Promise<GateRunResult> {
    return this.command<GateRunResult>({ type: "gate/run", stageId });
  }

  getGate(stageId: number): Promise<{ report: GateReport }> {
    return this.command<{ report: GateReport }>({ type: "gate/get", stageId });
  }

  getReview(stageId: number): Promise<{ report: ReviewReport }> {
    return this.command<{ report: ReviewReport }>({ type: "review/get", stageId });
  }

  /** 为 reviewing 阶段发起独立审查会话（reviewer role）。 */
  requestReview(stageId: number, agentId = "mock"): Promise<ReviewRequestResult> {
    return this.command<ReviewRequestResult>({ type: "review/request", stageId, agentId });
  }

  /** 恢复某阶段的会话（agent 断线后续接原上下文）。 */
  recoverSession(
    stageId: number,
    role: SessionRole = "producer",
    agentId?: string,
  ): Promise<{ recovered: boolean; sessionId?: string; message: string; reason?: string }> {
    return this.command({ type: "session/recover", stageId, role, agentId });
  }

  /**
   * 调整规范允许的可配置项（docs/03 §8，目前仅 maxReviewRounds）。
   *
   * 阶段进入 reviewing 后调用会被拒绝——改轮次上限会让已跑的轮次失去意义。
   * severity / 阶段集合 / 基线启用状态**不可配置**（会是完整绕过链）。
   */
  setConfig(input: {
    configKey: "maxReviewRounds" | "disabledStages";
    intValue?: number;
    intList?: number[];
    stageId?: number;
  }): Promise<{ ok: boolean; key: string; oldValue: unknown; newValue: unknown }> {
    return this.command({ type: "config/set", ...input });
  }

  /** 设置会话配置（模式/模型/推理等级）。agent 不支持时返回错误。 */
  setSessionConfig(input: {
    stageId: number;
    role?: SessionRole;
    optionId: string;
    valueId?: string;
    boolValue?: boolean;
  }): Promise<{ ok: boolean; optionId: string; valueId?: string }> {
    return this.command({ type: "session/set-config", ...input });
  }

  /** 各阶段会话健康状态。 */
  sessionStatus(): Promise<{ sessions: SessionHealth[] }> {
    return this.command<{ sessions: SessionHealth[] }>({ type: "session/status" });
  }

  /** 列出全部引擎与其能力（docs/02 §4.4）。 */
  listEngines(): Promise<{ engines: EngineDescription[] }> {
    return this.command<{ engines: EngineDescription[] }>({ type: "engine/list" });
  }

  /** 脚手架一个引擎工程。 */
  scaffoldEngine(engineId = "phaser", engineVersion = "4.2.1"): Promise<EngineResult> {
    return this.command<EngineResult>({ type: "engine/scaffold", engineId, engineVersion });
  }

  /** 构建引擎工程。 */
  buildEngine(engineId = "phaser"): Promise<EngineResult> {
    return this.command<EngineResult>({ type: "engine/build", engineId });
  }

  /** 运行到里程碑（编排器自动推进，遇到必须人工的地方停下）。 */
  runMilestone(input: {
    targetStage: number;
    mode?: string;
    maxStages?: number;
    maxDurationSec?: number;
    maxCostUsd?: number;
  }): Promise<MilestoneResult> {
    return this.command<MilestoneResult>({ type: "run/milestone", ...input });
  }

  /** 诊断某阶段为什么无法推进。 */
  diagnose(stageId: number): Promise<StageDiagnosisReport> {
    return this.command<StageDiagnosisReport>({ type: "stage/diagnose", stageId });
  }

  /** 人工提交视觉评分卡（agent 不可用时的兜底路径）。 */
  submitVision(input: {
    stageId: number;
    checkId: string;
    subject?: string;
    by?: string;
    dimensions: Record<string, number>;
    anomalies?: { region: string; description: string; severity: string }[];
  }): Promise<VisionSubmitResult> {
    return this.command<VisionSubmitResult>({ type: "vision/submit", ...input });
  }

  /** 读取导演台时间线。 */
  timeline(timelineId = "tl_intro"): Promise<TimelineArtifact> {
    return this.command<TimelineArtifact>({ type: "artifacts/timeline", timelineId });
  }

  /** 读取画板：语义 + 布局 + 陈旧/缺失诊断。 */
  canvas(boardId = "b_concept"): Promise<CanvasCombined> {
    return this.command<CanvasCombined>({ type: "artifacts/canvas", boardId });
  }

  /** 读取阶段 8 的动画配置表（帧动画查看器的数据源）。 */
  animationArtifact(): Promise<AnimationArtifact> {
    return this.command<AnimationArtifact>({ type: "artifacts/animation" });
  }

  /** 项目级用量与费用汇总（N6 成本面板）。 */
  usageSummary(): Promise<UsageSummary> {
    return this.command<UsageSummary>({ type: "usage/summary" });
  }

  /** 带意见让产出者修改（signable → T13；halted(needsHuman) → T2）。 */
  requestRevise(stageId: number, text: string, agentId = "mock"): Promise<ReviseResult> {
    return this.command<ReviseResult>({ type: "revise/request", stageId, text, agentId });
  }

  submitReview(stageId: number, report: ReviewReport): Promise<unknown> {
    return this.command({ type: "review/submit", stageId, report });
  }

  signoff(stageId: number, acknowledgedWarnings: string[], comment?: string): Promise<SignoffResult> {
    return this.command<SignoffResult>({
      type: "signoff/sign",
      stageId,
      acknowledgedWarnings,
      comment,
    });
  }

  getSignoff(stageId: number): Promise<SignoffLedger> {
    return this.command<SignoffLedger>({ type: "signoff/get", stageId });
  }

  initProject(name?: string): Promise<ProjectInitResult> {
    return this.command<ProjectInitResult>({ type: "project/init", name });
  }

  openSession(stageId: number, agentId = "mock"): Promise<{ sessionId: string; reused: boolean }> {
    return this.command<{ sessionId: string; reused: boolean }>({ type: "session/open", stageId, agentId });
  }

  /** 发起一轮 prompt；返回即表示已开始，流式内容通过 onEvent 到达。 */
  prompt(stageId: number, text: string): Promise<{ started: boolean }> {
    return this.command<{ started: boolean }>({ type: "session/prompt", stageId, text });
  }

  cancelSession(stageId: number): Promise<{ cancelled: boolean }> {
    return this.command<{ cancelled: boolean }>({ type: "session/cancel", stageId });
  }

  respondPermission(permissionId: number, optionId?: string): Promise<{ ok: boolean }> {
    return this.command<{ ok: boolean }>({ type: "session/permission/respond", permissionId, optionId });
  }

  analyzeImpact(changedFiles?: string[]): Promise<ImpactResult> {
    return this.command<ImpactResult>({ type: "impact/analyze", changedFiles });
  }

  onEvent(cb: (e: CoreEvent) => void): () => void {
    this.listeners.add(cb);
    return () => this.listeners.delete(cb);
  }

  request<T>(method: string, params?: unknown): Promise<T> {
    // 断线后立即失败，不让调用方傻等超时（15s 的静默是最糟的体验）。
    if (this.closedReason !== undefined) {
      return Promise.reject(new RpcErrorException({ code: -32000, message: this.closedReason }));
    }
    if (this.closed) {
      return Promise.reject(new Error("CoreClient 已关闭"));
    }
    const id = this.nextId++;
    const frame: Frame = { jsonrpc: "2.0", id, method, params };

    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`请求超时（${method}, ${this.timeoutMs}ms）`));
      }, this.timeoutMs);

      this.pending.set(id, {
        resolve: resolve as (v: unknown) => void,
        reject,
        timer,
      });

      try {
        this.transport.send(JSON.stringify(frame));
      } catch (e) {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(e);
      }
    });
  }

  /**
   * 调试开关：GAMEFLOW_DEBUG_BRIDGE=1 时把每个响应里**值为 null 的数组字段**
   * 打到控制台。用于快速定位"后端返回 null、前端当 [] 用"的白屏。
   */
  private debugScan(frame: Frame): void {
    const w = window as { __GF_DEBUG__?: boolean };
    if (!w.__GF_DEBUG__) return;
    const scan = (v: unknown, path: string, depth: number): void => {
      if (depth > 4 || v == null) {
        if (v === null && path) console.warn("[bridge] null 字段:", path);
        return;
      }
      if (Array.isArray(v)) return;
      if (typeof v === "object") {
        for (const [k, val] of Object.entries(v as Record<string, unknown>)) {
          scan(val, path ? `${path}.${k}` : k, depth + 1);
        }
      }
    };
    if ("result" in frame) scan((frame as { result: unknown }).result, "", 0);
  }

  private handleLine(line: string): void {
    let frame: Frame;
    try {
      frame = JSON.parse(line) as Frame;
      this.debugScan(frame);
    } catch {
      return; // 坏帧不应让 UI 崩溃
    }
    if (!frame || typeof frame !== "object") return;

    if (typeof frame.id === "number") {
      const p = this.pending.get(frame.id);
      if (!p) return; // 超时后迟到的响应
      clearTimeout(p.timer);
      this.pending.delete(frame.id);
      if (frame.error) {
        p.reject(new RpcErrorException(frame.error));
      } else {
        p.resolve(frame.result);
      }
      return;
    }

    if (frame.method === METHODS.event || frame.method === METHODS.state) {
      const seq = frame.seq ?? 0;
      if (seq > 0) {
        if (seq <= this.lastSeq) return; // 重复事件直接忽略（幂等）
        if (seq > this.lastSeq + 1) {
          this.opts.onSeqGap?.(this.lastSeq + 1, seq);
        }
        this.lastSeq = seq;
      }
      const payload = (frame.params ?? {}) as CoreEvent;
      for (const l of this.listeners) l(payload);
    }
  }

  close(): void {
    this.closed = true;
    this.unsub();
    this.unsubClose?.();
    this.markClosed("客户端已关闭");
    this.transport.close();
  }
}
