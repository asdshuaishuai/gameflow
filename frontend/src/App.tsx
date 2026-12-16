import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { CoreClient } from "./bridge/client";
import type {
  AgentEventPayload,
  CanvasCombined,
  DirectorTimeline,
  GateCheckResult,
  GateEvidence,
  UsageSummary,
  GateReport,
  HelloResult,
  PermissionPayload,
  ReviewReport,
  ReviewIssue,
  SignoffLedger,
  StateSnapshot,
  Stage,
} from "./bridge/protocol";
import { STAGES } from "./bridge/protocol";
import { ConversationView } from "./ui/ConversationView";
import { appendEvent, orchestrationFromEvent, type ConvItem } from "./ui/conversation";
import { createDesktopTransport } from "./bridge/desktop";
import { ConnectionPanel } from "./ui/ConnectionPanel";
import { UsagePanel } from "./ui/UsagePanel";
import { FrameInspector } from "./ui/FrameInspector";
import { CanvasView } from "./ui/CanvasView";
import { WorkbenchTabs, type WorkbenchTab } from "./ui/WorkbenchTabs";
import { DirectorView } from "./ui/DirectorView";
import { VisionFallback, type VisionCheck } from "./ui/VisionFallback";
import { DiagnosisPanel, type StageDiagnosis } from "./ui/DiagnosisPanel";
import {
  NotificationBell,
  NotificationCenterPanel,
  ToastStack,
  useNotificationFeed,
} from "./ui/NotificationCenter";
import { notificationFromEvent } from "./ui/notifications";
import { CommandPalette } from "./ui/CommandPalette";
import { BASE_COMMANDS, stageCommands, type Command } from "./ui/commandPalette";
import { parseAnimationConfig, type AnimationEntry } from "./ui/frameInspector";
import {
  ParallelBanner,
  lastLineOf,
  pickParallelStages,
  unreadCounts,
  type RunningStageCard,
} from "./ui/ParallelBanner";
import { EvidenceCard } from "./ui/EvidenceCard";
import { StageNav } from "./ui/StageNav";
import { StageGuide } from "./ui/StageGuide";
import { MilestoneRunner } from "./ui/MilestoneRunner";
import { OnboardingPanel } from "./ui/OnboardingPanel";

declare global {
  interface Window {
    __GAMEFLOW_CONFIG__?: { mockAgentCommand?: string[] };
  }
}

function mockAgentCommand(): string[] {
  return window.__GAMEFLOW_CONFIG__?.mockAgentCommand ?? ["mock-acp-agent"];
}

/** 状态文字（安全兜底：未知状态原样显示，不要因缺映射而白屏）。 */
function STAGE_STATUS_LABEL_SAFE(status: string): string {
  const map: Record<string, string> = {
    idle: "待开始",
    running: "运行中",
    gatable: "等待门禁",
    reviewing: "审查中",
    signable: "等待签署",
    signed: "已签署",
    halted: "已阻塞",
  };
  return map[status] ?? status;
}

/**
 * 把毫秒时间差格式化成 "3:21" / "1:02:03"。startMs 缺失或未来时返回 "0:00"。
 *
 * endMs 非空表示"回合已结束"——用固定终点算，计时冻结，不会继续上涨。
 * clockTick 仅用于让调用方在每秒 tick 时重渲染（值本身不参与计算）。
 */
export function formatElapsed(
  startMs: number | undefined,
  clockTick: number,
  endMs?: number,
): string {
  if (!startMs) return "0:00";
  void clockTick;
  const until = endMs ?? Date.now();
  const sec = Math.max(0, Math.floor((until - startMs) / 1000));
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  const mm = h > 0 ? String(m).padStart(2, "0") : String(m);
  const ss = String(s).padStart(2, "0");
  return h > 0 ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
}

/**
 * 是否展示"阶段引导卡"：阶段还没真正开始（idle / halted-gate_fail 且无对话记录）。
 * 已运行过或已有产出的阶段不给引导卡，避免把正在工作的阶段误当成空状态。
 */
function isFreshStage(st: Stage): boolean {
  return st.status === "idle" && !st.signoff && !st.currentGate && !st.currentReview;
}

/**
 * 状态 → agent 下一步动作的前端提示（与后端 guidanceFor 保持同构）。
 *
 * 界面要让用户看懂"现在轮到谁、下一步会发生什么"，而不是只有一句状态名。
 * 这里只做**展示性**推导；真正的编排指引由后端 guidance 字段给 agent。
 */
export function nextStepHint(status: string): string {
  switch (status) {
    case "idle":
      return "尚未开始。点「开始此阶段」让 agent 按清单产出。";
    case "running":
      return "agent 正在产出。可随时在右侧对话里插话或打断。";
    case "gatable":
      return "产出已提交，正在等门禁自检。失败会停在「已阻塞」并列出 blocking 项。";
    case "reviewing":
      return "门禁已过，独立审查者正在审核。此时不要改产出。";
    case "signable":
      return "门禁与审查均通过。请在右侧证据卡核对并签署（或带意见返工）。";
    case "signed":
      return "本阶段已签署。若上游变更会标记 ⟳ stale，需重新复核。";
    case "halted":
      return "已停下（门禁失败 / 审查超限 / 被取消）。看诊断面板决定下一步。";
    default:
      return "";
  }
}

export function App() {
  const [client, setClient] = useState<CoreClient | null>(null);
  const [hello, setHello] = useState<HelloResult | null>(null);
  // Core 断线原因（undefined = 正常）。断线后必须显著提示并禁用操作，
  // 否则用户看到的只是"所有操作都卡住"。
  const [coreClosed, setCoreClosed] = useState<string | undefined>();
  const [snapshot, setSnapshot] = useState<StateSnapshot | null>(null);
  const [connected, setConnected] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | undefined>();

  const [selected, setSelected] = useState(1);
  const [conv, setConv] = useState<Record<number, ConvItem[]>>({});
  const [runningStages, setRunningStages] = useState<Record<number, boolean>>({});
  const [permission, setPermission] = useState<PermissionPayload | null>(null);
  const [usage, setUsage] = useState<UsageSummary | null>(null);
  const [animations, setAnimations] = useState<AnimationEntry[]>([]);
  const [canvasData, setCanvasData] = useState<CanvasCombined | null>(null);
  // 主工作区当前标签（docs/05 §3.2：画布/导演台/帧动画是标签页，不再纵向堆叠）
  const [tab, setTab] = useState<string>("canvas");
  // 证据卡在侧栏里默认收起：它是查阅性质，对话流才是主战场
  const [evidenceOpen, setEvidenceOpen] = useState(false);
  const [visionChecks, setVisionChecks] = useState<VisionCheck[]>([]);
  const [visionSubmitted, setVisionSubmitted] = useState<Record<string, string>>({});
  const [diagnosis, setDiagnosis] = useState<StageDiagnosis | null>(null);
  // 通知中心 + 命令面板
  const notif = useNotificationFeed();
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [diagnosing, setDiagnosing] = useState(false);
  const [timeline, setTimeline] = useState<DirectorTimeline | null>(null);
  const [animFrames, setAnimFrames] = useState<Record<string, number>>({});

  // 布局：左右栏折叠 + 阶段开始/结束时间（状态栏计时用）。快捷键见下方 onKey。
  const [navCollapsed, setNavCollapsed] = useState(false);
  const [sideCollapsed, setSideCollapsed] = useState(false);
  const [stageStartedAt, setStageStartedAt] = useState<Record<number, number>>({});
  // 回合结束时刻：计时在 turn 结束后**冻结**（否则状态栏会一直往上涨，
  // 让人误以为还在跑）。下一次 turn 开始时清掉。
  const [stageEndedAt, setStageEndedAt] = useState<Record<number, number>>({});
  // 里程碑运行浮层（范围预览后再运行）。
  const [milestoneOpen, setMilestoneOpen] = useState(false);
  // 每秒跳动一次，驱动状态栏的运行计时（只在有阶段运行时才需要）。
  const [clock, setClock] = useState(0);
  useEffect(() => {
    const anyRunning = Object.values(runningStages).some(Boolean);
    if (!anyRunning) return;
    const t = setInterval(() => setClock((v) => v + 1), 1000);
    return () => clearInterval(t);
  }, [runningStages]);

  // 画布：任何阶段都可能存在（概念板贯穿前期），失败就置空。
  useEffect(() => {
    if (!client) return;
    let cancelled = false;
    client
      .canvas()
      .then((c) => {
        if (!cancelled) setCanvasData(c);
      })
      .catch(() => {
        if (!cancelled) setCanvasData(null);
      });
    return () => {
      cancelled = true;
    };
  }, [client, snapshot?.revision]);

  // 导演台时间线（存在才显示）
  useEffect(() => {
    if (!client) return;
    let cancelled = false;
    client
      .timeline()
      .then((t) => {
        if (cancelled) return;
        setTimeline(t.timeline);
        setAnimFrames(t.animFrames ?? {});
      })
      .catch(() => {
        if (!cancelled) setTimeline(null);
      });
    return () => {
      cancelled = true;
    };
  }, [client, snapshot?.revision]);

  // 阶段 8 才加载动画配置（帧动画查看器的数据源）。
  useEffect(() => {
    if (!client || selected !== 8) return;
    let cancelled = false;
    client
      .animationArtifact()
      .then((a) => {
        if (cancelled) return;
        const { animations: parsed } = parseAnimationConfig(a.config);
        // 把 QC 报告合并进每条动画（配置表里可能没写 qc）
        const withQC = parsed.map((an) => ({ ...an, qc: an.qc ?? (a.qc as never) }));
        setAnimations(withQC);
      })
      .catch(() => {
        if (!cancelled) setAnimations([]);
      });
    return () => {
      cancelled = true;
    };
  }, [client, selected]);
  // seen 记录"上次查看某阶段时的条目数"，用于算未读角标。
  const [seen, setSeen] = useState<Record<number, number>>({});
  const [gate, setGate] = useState<GateReport | null>(null);
  const [review, setReview] = useState<ReviewReport | null>(null);
  const [ledger, setLedger] = useState<SignoffLedger | null>(null);

  const selectedRef = useRef(selected);
  selectedRef.current = selected;

  const stages: Stage[] = useMemo(() => snapshot?.stages ?? [], [snapshot]);

  const totals = useMemo(() => {
    const acc: Record<number, number> = {};
    for (const [k, v] of Object.entries(conv)) acc[Number(k)] = v.length;
    return acc;
  }, [conv]);
  const unread = useMemo(() => unreadCounts(totals, seen, selected), [totals, seen, selected]);
  const currentStage = useMemo(
    () => stages.find((s) => s.id === selected) ?? null,
    [stages, selected],
  );

  /**
   * 需要用户处理的阶段（琥珀色"轮到你了"，docs/05 §4.1 / V5）。
   *
   * 判据只取"必须由人决定"的状态，不用"有新消息"——那是未读角标的职责。
   * 琥珀色的专属含义就是"等你"；混进"有新内容"会让这个信号失效。
   */
  const needsAttention = useMemo(() => {
    const set = new Set<number>();
    for (const s of stages) {
      if (s.status === "signable" || s.flags.needsHuman) set.add(s.id);
    }
    if (permission) {
      const pid = Number((permission as unknown as { stageId?: number }).stageId);
      if (pid) set.add(pid);
    }
    return set;
  }, [stages, permission]);

  /**
   * 引导卡的"输入就绪"判断：该阶段的所有硬依赖是否都已签署。
   * 依赖图来自协议常量 STAGES（与后端 internal/graph 一致，有守护测试）。
   */
  const guideReady = useMemo(() => {
    if (!currentStage) return true;
    const meta = STAGES.find((s) => s.id === currentStage.id);
    if (!meta || meta.deps.length === 0) return true;
    return meta.deps.every((d) => stages.find((s) => s.id === d)?.status === "signed");
  }, [currentStage, stages]);

  const guideReadyHint = useMemo(() => {
    if (!currentStage) return "";
    const meta = STAGES.find((s) => s.id === currentStage.id);
    if (!meta) return "";
    const missing = meta.deps.filter((d) => stages.find((s) => s.id === d)?.status !== "signed");
    return missing.length > 0 ? `等待 ${missing.map((d) => "阶段 " + d).join("、")} 签署` : "";
  }, [currentStage, stages]);

  // L2 未通过的检查项：从最近门禁报告的 L2 层收集（供人工兜底提交）
  useEffect(() => {
    if (!client || !currentStage) {
      setVisionChecks([]);
      return;
    }
    let cancelled = false;
    client
      .getGate(selected)
      .then((g) => {
        if (cancelled) return;
        const l2 = g?.report?.layers?.L2;
        if (!l2 || l2.status === "pass" || l2.status === "not_applicable") {
          setVisionChecks([]);
          return;
        }
        const pending = (l2.checks ?? [])
          .filter((c: GateCheckResult) => c.status !== "pass")
          .map((c: GateCheckResult) => ({
            checkId: c.checkId,
            title: c.title ?? c.checkId,
            paths: (c.evidence ?? []).map((e: GateEvidence) => e.path ?? "").filter(Boolean),
          }));
        setVisionChecks(pending);
      })
      .catch(() => {
        if (!cancelled) setVisionChecks([]);
      });
    return () => {
      cancelled = true;
    };
  }, [client, selected, currentStage, snapshot?.revision]);

  const loadEvidence = useCallback(async (c: CoreClient, stageId: number) => {
    const [g, r, l] = await Promise.all([
      c.getGate(stageId).then((x) => x.report).catch(() => null),
      c.getReview(stageId).then((x) => x.report).catch(() => null),
      c.getSignoff(stageId).catch(() => null),
    ]);
    setGate(g);
    setReview(r);
    setLedger(l);
  }, []);

  const refresh = useCallback(
    async (c: CoreClient) => {
      const s = await c.stateGet();
      setSnapshot(s);
      await loadEvidence(c, selectedRef.current);
      // 用量是全局的，随刷新一起更新（失败不影响其余界面）。
      await c.usageSummary().then(setUsage).catch(() => {});
    },
    [loadEvidence],
  );


  /**
   * 编排卡片：把引擎事件内联进对话流（docs/05 §4.2.1）。
   *
   * 顺序按时间线走：阶段产出 → 门禁 → 审查 → 签署。
   * 这些不是"agent 说的话"，但用户需要和 agent 消息在同一条时间线上看，
   * 否则就得在对话与右侧证据卡之间来回对照。
   */
  const orchestrationCards: ConvItem[] = useMemo(() => {
    const cards: ConvItem[] = [];
    if (!currentStage) return cards;

    if (gate) {
      const r = gate;
      const l0 = r.layers?.L0;
      const l1 = r.layers?.L1;
      const l2 = r.layers?.L2;
      const mark = (l?: { status?: string }) =>
        !l ? "—" : l.status === "pass" ? "✓" : l.status === "not_applicable" ? "—" : "✗";
      const details = [...(l0?.checks ?? []), ...(l1?.checks ?? [])].map(
        (c) => `${c.status === "pass" ? "✓" : "✗"} ${c.checkId}${c.detail ? " — " + c.detail : ""}`,
      );
      cards.push({
        kind: "orchestration",
        stage: "gate",
        title: `门禁 · 阶段 ${currentStage.id}`,
        summary: `L0 ${mark(l0)} · L1 ${mark(l1)} · L2 ${mark(l2)}`,
        tone: r.overall === "pass" ? "pass" : r.overall === "fail" ? "fail" : "pending",
        details,
      });
    }

    if (review) {
      const rr = review;
      const dims = Object.entries(rr.dimensions ?? {})
        .map(([k, v]) => `${k} ${(v as { score?: number }).score ?? "?"}`)
        .join(" · ");
      const issues = (rr.issues ?? []).map(
        (i: ReviewIssue) =>
          `${i.severity} ${i.title}${i.evidence ? " — " + i.evidence : ""}`,
      );
      cards.push({
        kind: "orchestration",
        stage: "review",
        title: `审查 · 第 ${rr.round ?? 1} 轮`,
        summary: `${String(rr.verdict ?? "").toUpperCase()}${dims ? " · " + dims : ""}`,
        tone: rr.verdict === "pass" ? "pass" : "fail",
        details: issues,
      });
    }

    if (currentStage.signoff) {
      cards.push({
        kind: "orchestration",
        stage: "signoff",
        title: `签署 · 阶段 ${currentStage.id}`,
        summary: `已签署 · 绑定 gateRevision ${currentStage.signoff.gateRevision ?? "?"}`,
        tone: "pass",
        details: currentStage.signoff.baselineHash
          ? [`基线 ${currentStage.signoff.baselineHash}`]
          : undefined,
      });
    }

    return cards;
  }, [currentStage, gate, review]);

  /**
   * 对话流最终条目 = agent 消息 + 事件驱动的编排卡片（真实时间线）
   *                + 拉取式的"当前状态"卡（仅补事件流未覆盖的类别）。
   *
   * 为什么要去重：事件卡片按发生顺序记录（返工两次就有两张门禁卡），
   * 拉取式卡片只表达"现在是什么"。两者同时无条件追加会重复且错位。
   * 规则：事件流里已出现某类（gate/review/signoff）卡片，就不再补拉取式同类；
   * 只在"刚打开页面、还没有实时事件"时用拉取式兜底，保证一眼能看到当前状态。
   */
  const convItems: ConvItem[] = useMemo(() => {
    const live = conv[selected] ?? [];
    const isOrch = (it: ConvItem): it is Extract<ConvItem, { kind: "orchestration" }> =>
      it.kind === "orchestration";
    const seen = new Set<string>();
    for (const it of live) {
      if (isOrch(it)) seen.add(it.stage);
    }
    const filler = orchestrationCards.filter((c) => isOrch(c) && !seen.has(c.stage));
    return [...live, ...filler];
  }, [conv, selected, orchestrationCards]);

  /**
   * 主工作区标签页定义（docs/05 §3.2）。
   *
   * 规范：画布/导演台/帧动画是**标签页**，不是并列的散块；
   * 且"仅在相关阶段出现"——但概念板贯穿前期，所以画布始终保留入口，
   * 没数据时给出引导而不是消失（消失会让人以为功能不存在）。
   */
  const workbenchTabs: WorkbenchTab[] = useMemo(() => {
    const nodeCount = canvasData?.board?.nodes?.length ?? 0;
    const animCount = animations?.length ?? 0;
    return [
      {
        id: "canvas",
        label: "画布",
        badge: nodeCount > 0 ? String(nodeCount) : undefined,
        render: () =>
          canvasData ? (
            <CanvasView data={canvasData} />
          ) : (
            <section className="panel">
              <h2>还没有画布</h2>
              <p className="hint">
                画布用于把概念、系统与关卡的关系画出来。agent 可以通过
                <code>gameflow_canvas_upsert_node</code> 建板加节点；
                也可以在对话里描述结构，让它代你画。
              </p>
            </section>
          ),
      },
      {
        id: "director",
        label: "导演台",
        render: () => <DirectorView timeline={timeline} animFrames={animFrames} />,
      },
      {
        id: "frames",
        label: "帧动画",
        badge: animCount > 0 ? String(animCount) : undefined,
        // 规范要求"仅在相关阶段出现"：帧动画属于阶段 8（抽帧动画）之后的产物。
        disabledReason:
          selected < 8
            ? "帧动画在阶段 8（精灵图与视频抽帧）之后才有；当前阶段还没有动画产物。"
            : undefined,
        render: () => <FrameInspector animations={animations} />,
      },
    ];
  }, [
    canvasData,
    animations,
    conv,
    selected,
    runningStages,
    permission,
    busy,
    error,
    timeline,
    animFrames,
  ]);

  const parallelCards: RunningStageCard[] = useMemo(
    () =>
      pickParallelStages(stages, selected).map((st) => ({
        stage: st,
        lastLine: lastLineOf(conv[st.id]),
        unread: unread[st.id] ?? 0,
      })),
    [stages, selected, conv, unread],
  );

  /** 读取选中阶段的证据（门禁/审查/签署账本）。没有就置空，不当作错误。 */


  useEffect(() => {
    let c: CoreClient | null = null;
    let off: (() => void) | undefined;
    let disposed = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    try {
      c = new CoreClient(createDesktopTransport());
      c.onClosed((reason) => setCoreClosed(reason ?? "核心已断开"));
      const cc = c;
      setClient(cc);

      off = cc.onEvent((e) => {
        if (disposed) return;

        const type = String(e.type ?? "");
        const stageId = Number(e.stageId);

        // —— agent 流式事件：按阶段累积条目（纯 reducer，见 ui/conversation.ts） ——
        if (type === "agent.event") {
          const ev = e.event as AgentEventPayload | undefined;
          if (stageId && ev) {
            setConv((prev) => ({ ...prev, [stageId]: appendEvent(prev[stageId] ?? [], ev) }));
            // agent 内部的权限/澄清等也可能需要通知（notificationFromEvent 只认少数）。
            const n = notificationFromEvent(ev as unknown as Record<string, unknown>);
            if (n) notif.setItems((prev) => [n, ...prev].slice(0, 100));
          }
        } else if (type === "agent.turn.started") {
          if (stageId) {
            setRunningStages((prev) => ({ ...prev, [stageId]: true }));
            setStageStartedAt((prev) => ({ ...prev, [stageId]: Date.now() }));
            // 新回合开始：清掉上一回合的冻结时刻，计时重新走。
            setStageEndedAt((prev) => {
              if (!(stageId in prev)) return prev;
              const next = { ...prev };
              delete next[stageId];
              return next;
            });
          }
        } else if (type === "agent.turn") {
          if (stageId) {
            setRunningStages((prev) => ({ ...prev, [stageId]: false }));
            setStageEndedAt((prev) => ({ ...prev, [stageId]: Date.now() }));
          }
        } else if (type === "agent.permission") {
          setPermission(e as unknown as PermissionPayload);
        } else if (type === "agent.disconnected") {
          // agent 意外退出：清掉该 agent 的运行标记（无法知道属于哪个阶段，保守不动 runningStages）。
          // 但必须让用户看见——否则界面停在"运行中"而实际已死。
        }

        // —— 编排事件：统一转成通知 + 对话流卡片 ——
        //
        // 早期这里只在 agent.event 分支调用 notificationFromEvent，于是
        // gate.reported / review.completed / signoff.signed / review.escalated /
        // agent.disconnected / gate.error / milestone.stopped 这些**顶层编排事件**
        // 全部被静默吞掉：docs/05 §9 的四级通知与 §4.2.1 的"编排事件内联系统卡片"
        // 都形同虚设（通知中心永远空、对话流只有 agent 说话）。
        if (type !== "agent.event") {
          const n = notificationFromEvent(e as unknown as Record<string, unknown>);
          if (n) notif.setItems((prev) => [n, ...prev].slice(0, 100));

          const card = orchestrationFromEvent(e as unknown as Record<string, unknown>);
          if (card && stageId) {
            setConv((prev) => ({ ...prev, [stageId]: [...(prev[stageId] ?? []), card] }));
          }
        }

        // 状态类事件仍需要刷新快照与证据卡；合并成一次。
        if (timer) clearTimeout(timer);
        timer = setTimeout(() => {
          void refresh(cc).catch(() => {});
        }, 60);
      });

      cc.hello()
        .then(async (h) => {
          if (disposed) return;
          setHello(h);
          setConnected(true);
          await refresh(cc);
        })
        .catch((e: unknown) => {
          if (!disposed) setError(e instanceof Error ? e.message : String(e));
        });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }

    return () => {
      disposed = true;
      if (timer) clearTimeout(timer);
      off?.();
      c?.close();
    };
  }, [refresh]);

  const onSelect = useCallback(
    async (id: number) => {
      setSelected(id);
      selectedRef.current = id;
      // 切到某阶段即视为已读：记录当前条目数。
      setSeen((prev) => ({ ...prev, [id]: (conv[id] ?? []).length }));
      setGate(null);
      setReview(null);
      setLedger(null);
      if (client) await loadEvidence(client, id).catch(() => {});
    },
    [client, loadEvidence],
  );

  const runGate = useCallback(async () => {
    if (!client) return;
    setBusy(true);
    setError(undefined);
    try {
      await client.runGate(selected);
      await refresh(client);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }, [client, refresh, selected]);

  const revise = useCallback(
    async (comment: string) => {
      if (!client) return;
      setBusy(true);
      setError(undefined);
      try {
        const out = await client.requestRevise(selected, comment, "mock");
        if (!out.sent && out.hint) setError(out.hint);
        await refresh(client);
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setBusy(false);
      }
    },
    [client, refresh, selected],
  );

  const requestReview = useCallback(async () => {
    if (!client) return;
    setBusy(true);
    setError(undefined);
    try {
      await client.requestReview(selected, "mock");
      await refresh(client);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }, [client, refresh, selected]);

  const sign = useCallback(
    async (warnings: string[]) => {
      if (!client) return;
      setBusy(true);
      setError(undefined);
      try {
        await client.signoff(selected, warnings, "UI 签署");
        await refresh(client);
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setBusy(false);
      }
    },
    [client, refresh, selected],
  );

  const send = useCallback(
    async (text: string) => {
      if (!client) return;
      setBusy(true);
      setError(undefined);
      try {
        // 惰性开会话：同一阶段复用同一 producer 会话。
        await client.openSession(selected, "mock");
        setRunningStages((prev) => ({ ...prev, [selected]: true }));
        setStageStartedAt((prev) => ({ ...prev, [selected]: prev[selected] ?? Date.now() }));
        await client.prompt(selected, text);
      } catch (e) {
        setRunningStages((prev) => ({ ...prev, [selected]: false }));
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setBusy(false);
      }
    },
    [client, selected],
  );

  /**
   * 开始此阶段（引导卡按钮，docs/05 §5.1）。
   *
   * 发一条"按清单产出"的指令，让 agent 先自检门禁到 pass——与编排器自动
   * 发起产出的提示词保持一致（producerPrompt），避免两条入口行为漂移。
   */
  const startStage = useCallback(async () => {
    const st = stages.find((s) => s.id === selected);
    const name = st?.name ?? "";
    await send(
      `开始阶段 ${selected}「${name}」。请先调用 gameflow_stage_get(stage=${selected}) 读取该阶段的检查要求与产出清单，` +
        `在 context/ 下补齐必需产出，然后调用 gameflow_gate_run(stage=${selected}) 自检；` +
        `若未通过，按 blocking 项补齐后重跑，直到 overall=pass。完成后简短汇报。`,
    );
  }, [send, selected, stages]);

  /** 先和 agent 讨论：不启动产出，只开一个会话让用户先聊需求（docs/05 §4.2.3）。 */
  const discussStage = useCallback(async () => {
    if (!client) return;
    setBusy(true);
    setError(undefined);
    try {
      await client.openSession(selected, "mock");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }, [client, selected]);

  /** 运行到里程碑（浮层确认后执行）。 */
  const runMilestoneNow = useCallback(
    async (input: { targetStage: number; maxCostUsd?: number }) => {
      if (!client) return;
      setMilestoneOpen(false);
      setBusy(true);
      setError(undefined);
      try {
        const res = await client.runMilestone({
          targetStage: input.targetStage,
          maxCostUsd: input.maxCostUsd,
        });
        // 停下原因直接回给用户（这是"为什么停"的答案，不该藏在 JSON 里）。
        notif.setItems((prev) =>
          [
            {
              id: `milestone-done-${Date.now()}`,
              level: res.stopped ? ("notice" as const) : ("info" as const),
              title: `运行到阶段 ${res.target} 已结束（${res.reason}）`,
              detail: res.message,
              at: Date.now(),
            },
            ...prev,
          ].slice(0, 100),
        );
        await refresh(client);
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setBusy(false);
      }
    },
    [client, notif, refresh],
  );

  const cancel = useCallback(async () => {
    if (!client) return;
    try {
      await client.cancelSession(selected);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [client, selected]);

  const respondPermission = useCallback(
    async (optionId?: string) => {
      if (!client || !permission) return;
      try {
        await client.respondPermission(permission.requestId, optionId);
        setPermission(null);
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
      }
    },
    [client, permission],
  );

  const initProject = useCallback(async () => {
    if (!client) return;
    setBusy(true);
    setError(undefined);
    try {
      await client.initProject("GameFlow 项目");
      await refresh(client);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }, [client, refresh]);

  const onConnect = useCallback(async () => {
    if (!client) return;
    setBusy(true);
    setError(undefined);
    try {
      await client.connectAgent("mock", mockAgentCommand());
      await refresh(client);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }, [client, refresh]);

  const submitVision = useCallback(
    async (
      checkId: string,
      dimensions: Record<string, number>,
      anomalies: { region: string; description: string; severity: string }[],
    ) => {
      if (!client) return;
      setBusy(true);
      setError(undefined);
      try {
        const out = await client.submitVision({
          stageId: selected, checkId, dimensions, anomalies, by: "human:local",
        });
        setVisionSubmitted((prev) => ({ ...prev, [checkId]: out.verdict }));
        await refresh(client);
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setBusy(false);
      }
    },
    [client, refresh, selected],
  );

  /**
   * 编排卡片上的就地动作分发（docs/05 I5：在事件发生的地方完成，不跳转）。
   *
   * - diagnose：跑一次诊断（结果出现在诊断面板，不切换视图）
   * - sign：展开证据卡（签署仍需人在证据卡里核对后完成——不提供一键签署）
   * - revise：展开证据卡的意见输入（返修意见由人写）
   */
  const handleOrchAction = useCallback(
    (a: { kind: "revise" | "sign" | "diagnose" | "review" }) => {
      switch (a.kind) {
        case "diagnose":
          if (client) {
            setDiagnosing(true);
            client
              .diagnose(selected)
              .then((d) => setDiagnosis(d as unknown as StageDiagnosis))
              .catch(() => setDiagnosis(null))
              .finally(() => setDiagnosing(false));
          }
          break;
        case "sign":
        case "revise":
          // 展开证据卡：签署/返修都必须先看证据、由人决定，卡片只负责把人带到那里。
          setEvidenceOpen(true);
          break;
        case "review":
          void requestReview();
          break;
      }
    },
    [client, requestReview, selected],
  );

  // 全局快捷键（docs/05 §8 / I7 键盘优先）
  useEffect(() => {
    const isTyping = (t: EventTarget | null) => {
      const tag = (t as HTMLElement | null)?.tagName;
      return tag === "INPUT" || tag === "TEXTAREA" || (t as HTMLElement | null)?.isContentEditable;
    };

    /**
     * 跳到"上一个/下一个需处理的阶段"（Alt+↑/↓，docs/05 §8）。
     *
     * 只在这些阶段之间跳转，而不是把所有十个阶段串起来——高频诉求是
     * "哪一步在等我"，逐个阶段翻反而低效。没有需处理的阶段时不动。
     */
    const jumpAttention = (dir: 1 | -1) => {
      const list = stages
        .filter((s) => s.status === "signable" || s.flags.needsHuman)
        .map((s) => s.id)
        .sort((a, b) => a - b);
      if (list.length === 0) return;
      const idx = list.indexOf(selected);
      const next =
        idx < 0
          ? list[0]!
          : list[(idx + dir + list.length) % list.length]!;
      void onSelect(next);
    };

    const onKey = (e: KeyboardEvent) => {
      const mod = e.ctrlKey || e.metaKey;
      if (mod && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen(true);
      } else if (mod && /^[0-9]$/.test(e.key) && !e.shiftKey && !e.altKey) {
        // Ctrl+1…9 → 阶段 1…9；Ctrl+0 → 阶段 10（docs/05 §8）
        e.preventDefault();
        const stage = e.key === "0" ? 10 : Number(e.key);
        void onSelect(stage);
      } else if (mod && e.key === "\\") {
        // Ctrl+\ 折叠/展开右侧栏（docs/05 §8）
        e.preventDefault();
        setSideCollapsed((v) => !v);
      } else if (mod && e.key === "[") {
        // Ctrl+[ 折叠/展开左侧阶段导航
        e.preventDefault();
        setNavCollapsed((v) => !v);
      } else if (mod && e.key === ".") {
        // Ctrl+. 暂停/恢复当前阶段
        e.preventDefault();
        if (client) void client.applyStage(selected, "PAUSE").catch(() => {});
      } else if (e.key === "Escape" && !paletteOpen) {
        // Esc 取消当前阶段运行（只在运行中；避免误触非运行阶段）
        if (runningStages[selected]) {
          e.preventDefault();
          void cancel();
        }
      } else if (e.altKey && (e.key === "ArrowDown" || e.key === "ArrowUp") && !isTyping(e.target)) {
        e.preventDefault();
        jumpAttention(e.key === "ArrowDown" ? 1 : -1);
      } else if (e.key === "?" && !paletteOpen) {
        if (!isTyping(e.target)) {
          e.preventDefault();
          setPaletteOpen(true);
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [client, onSelect, paletteOpen, runningStages, selected, stages, cancel]);

  const paletteCommands: Command[] = [
    ...BASE_COMMANDS,
    ...stageCommands(stages.map((s) => ({ id: s.id, name: s.name, status: s.status }))),
  ];

  const runCommand = useCallback(
    (cmd: Command) => {
      if (cmd.id.startsWith("jump.stage.")) {
        const id = Number(cmd.id.split(".").pop());
        if (!Number.isNaN(id)) void onSelect(id);
        return;
      }
      switch (cmd.id) {
        case "action.runGate":
          void runGate();
          break;
        case "action.requestReview":
          void requestReview();
          break;
        case "action.diagnose":
          if (client) {
            setDiagnosing(true);
            client
              .diagnose(selected)
              .then((d) => setDiagnosis(d as unknown as StageDiagnosis))
              .catch(() => setDiagnosis(null))
              .finally(() => setDiagnosing(false));
          }
          break;
        case "action.startMilestone":
          // 打开范围预览浮层，而不是裸调 run/milestone（docs/05 §5.2）：
          // 让用户在按下之前看到执行范围、并行关系、停下条件与用量。
          setMilestoneOpen(true);
          break;
        case "setting.usage":
          if (client) void refresh(client);
          break;
        case "help.notifications":
          notif.setOpen(true);
          break;
      }
    },
    [client, notif, onSelect, refresh, requestReview, runGate, selected],
  );

  return (
    <div className="app">
      <header className="topbar">
        <div className="brand">
          <strong>GameFlow</strong>
          <span className="tag">M1 · 流水线</span>
        </div>
        <div className="topbar__right">
          <NotificationBell items={notif.items} onOpen={() => notif.setOpen((v) => !v)} />
        </div>
        <div className="topbar__meta">
          {hello ? (
            <>
              <span>core {hello.coreVersion}</span>
              <span title={hello.projectRoot}>{hello.projectRoot}</span>
              {coreClosed ? (
                <span className="topbar__err" title={coreClosed}>
                  ✕ 核心已断开
                </span>
              ) : null}
              {/* agent 侧工具缺失是"静默失效"：agent 能对话但拿不到 gameflow_* 工具，
                  表现成"很努力但阶段推不动"。必须显著提示，不能让用户自己猜。 */}
              {hello.agentTools && !hello.agentTools.configured ? (
                <span className="topbar__warn" title={hello.agentTools.hint}>
                  ⚠ agent 工具未就绪
                </span>
              ) : null}
            </>
          ) : (
            <span className="hint">未连接核心</span>
          )}
        </div>
      </header>

      {/* 核心断开横幅：断线后几乎所有操作都会失败，顶栏一个小字不够——
          必须在主区域显著提示"发生了什么、怎么办"。非模态、不遮挡布局。 */}
      {coreClosed ? (
        <div className="connbanner" role="alert">
          <span className="connbanner__icon" aria-hidden>✕</span>
          <span className="connbanner__text">
            核心进程已断开：{coreClosed}。界面上的操作会立即失败（不会再静默等待超时）。
            请从桌面壳重启核心，或重新打开应用。
          </span>
        </div>
      ) : null}

      {notif.open ? (
        <NotificationCenterPanel
          items={notif.items}
          onAck={notif.ack}
          onAckAll={notif.ackAll}
          onJump={(id) => {
            void onSelect(id);
            notif.setOpen(false);
          }}
          onClose={() => notif.setOpen(false)}
        />
      ) : null}

      <ToastStack
        items={notif.items}
        onAck={notif.ack}
        onJump={(id) => void onSelect(id)}
      />

      <CommandPalette
        commands={paletteCommands}
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        onRun={runCommand}
      />

      <MilestoneRunner
        open={milestoneOpen}
        stages={stages}
        defaultTarget={selected}
        usage={usage}
        busy={busy}
        onClose={() => setMilestoneOpen(false)}
        onRun={(input) => void runMilestoneNow(input)}
      />

      <div className={"workspace" + (navCollapsed ? " workspace--nav-collapsed" : "") + (sideCollapsed ? " workspace--side-collapsed" : "")}>
        <StageNav
          stages={stages}
          selected={selected}
          unread={unread}
          needsAttention={needsAttention}
          onSelect={(id) => void onSelect(id)}
        />

        <main className="main">
          <ParallelBanner others={parallelCards} onSelect={(id) => void onSelect(id)} />
          {currentStage && isFreshStage(currentStage) && (conv[selected] ?? []).length === 0 ? (
            <StageGuide
              stage={currentStage}
              ready={guideReady}
              readyHint={guideReadyHint}
              checkCount={undefined}
              busy={busy}
              connected={connected}
              onStart={() => void startStage()}
              onDiscuss={() => void discussStage()}
            />
          ) : currentStage ? (
            <section className="panel">
              <h2>
                阶段 {currentStage.id} · {currentStage.name}
              </h2>
              <p className="hint">
                状态 {currentStage.status}
                {currentStage.flags.stale ? " · 上游已变更（需复核）" : ""}
                {currentStage.flags.needsHuman ? " · 需要人工裁决" : ""}
                {currentStage.haltedReason ? " · 停止原因: " + currentStage.haltedReason : ""}
              </p>
              {/* 下一步提示：让用户知道"现在轮到谁、接下来会发生什么"（V3）。 */}
              {nextStepHint(currentStage.status) ? (
                <p className="main__next">{nextStepHint(currentStage.status)}</p>
              ) : null}
            </section>
          ) : (
            <section className="panel">
              <h2>阶段 {selected}</h2>
              <p className="hint">该阶段还没有状态文档。核心会在首次启动时创建。</p>
            </section>
          )}

          <WorkbenchTabs
            tabs={workbenchTabs}
            active={tab}
            onSelect={setTab}
          />

          {stages.length === 0 ? (
            <OnboardingPanel
              connected={connected}
              hasProject={false}
              hasAgent={(snapshot?.agents ?? []).length > 0}
              agentToolsReady={Boolean(hello?.agentTools?.configured)}
              agentToolsHint={hello?.agentTools?.hint}
              busy={busy}
              onInitProject={() => void initProject()}
              onConnectAgent={() => void onConnect()}
            />
          ) : null}

          <DiagnosisPanel
            report={diagnosis}
            loading={diagnosing}
            onRefresh={() => {
              if (!client) return;
              setDiagnosing(true);
              client
                .diagnose(selected)
                .then((d) => setDiagnosis(d as unknown as StageDiagnosis))
                .catch(() => setDiagnosis(null))
                .finally(() => setDiagnosing(false));
            }}
          />

          {visionChecks.length > 0 ? (
            <VisionFallback
              checks={visionChecks}
              submitted={visionSubmitted}
              busy={busy}
              onSubmit={(id, dims, anomalies) => void submitVision(id, dims, anomalies)}
            />
          ) : null}

          <UsagePanel
            summary={usage}
            loading={busy}
            error={undefined}
            onRefresh={() => {
              if (client) void refresh(client);
            }}
          />

          <ConnectionPanel
            agents={snapshot?.agents ?? []}
            connected={connected}
            busy={busy}
            error={error}
            onConnect={() => void onConnect()}
            onDisconnect={(id) => {
              if (!client) return;
              void client
                .disconnectAgent(id)
                .then(() => refresh(client))
                .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)));
            }}
          />
        </main>

        {/* 右侧栏：对话流常驻上方，证据卡在下。
            布局依据（用户明确要求）：对话流**固定在右侧**，
            中间是随功能变化的工作区。对话是贯穿始终的交互面，
            不该被塞进"视图切换"里——切到画布时也要能跟 agent 说话。 */}
        <aside className="sidepanel">
          <section className="sidepanel__chat" aria-label="对话流">
            <ConversationView
              items={convItems}
              running={Boolean(runningStages[selected])}
              permission={permission}
              busy={busy}
              error={error}
              onSend={(text) => void send(text)}
              onCancel={() => void cancel()}
              onPermission={(optionId) => void respondPermission(optionId)}
              onAction={handleOrchAction}
            />
          </section>
          <section
            className={"sidepanel__evidence" + (evidenceOpen ? " is-open" : "")}
            aria-label="证据"
          >
            <button
              type="button"
              className="sidepanel__toggle"
              aria-expanded={evidenceOpen}
              onClick={() => setEvidenceOpen((v) => !v)}
            >
              {evidenceOpen ? "▾ 收起证据" : "▸ 展开证据（门禁 / 审查 / 签署）"}
            </button>
            {currentStage ? (
              <EvidenceCard
                stage={currentStage}
                gate={gate}
                review={review}
                ledger={ledger}
                busy={busy}
                error={error}
                onRunGate={() => void runGate()}
                onSign={(w) => void sign(w)}
                onRequestReview={() => void requestReview()}
                onRevise={(comment) => void revise(comment)}
              />
            ) : (
              <div className="evidence evidence--empty">
                <p className="hint">选择左侧阶段查看证据。</p>
              </div>
            )}
          </section>
        </aside>
      </div>

      {/* 状态栏（docs/05 §3.1 / §4.5）：一眼回答"谁在跑、跑多久、卡在哪、轮到谁"。
          这是 V3 验收项的落点——任何时刻界面都要能给出这三个答案。 */}
      <footer className="statusbar" role="status" aria-label="状态栏">
        <div className="statusbar__left">
          <span className={"dot " + (connected ? "dot--ok" : "dot--off")} aria-hidden />
          <span>{connected ? "核心已连接" : "核心未连接"}</span>
          {(snapshot?.agents ?? []).length > 0 ? (
            <span className="statusbar__sep">·</span>
          ) : null}
          {(snapshot?.agents ?? []).map((a) => (
            <span key={a.id} className="statusbar__agent">
              {a.id}
            </span>
          ))}
        </div>
        <div className="statusbar__mid">
          {currentStage ? (
            <>
              <strong>
                {currentStage.id} {currentStage.name}
              </strong>
              <span className="statusbar__sep">·</span>
              <span>{STAGE_STATUS_LABEL_SAFE(currentStage.status)}</span>
              {stageStartedAt[selected] ? (
                <>
                  <span className="statusbar__sep">·</span>
                  <span
                    className={"statusbar__timer" + (runningStages[selected] ? "" : " is-frozen")}
                    title={runningStages[selected] ? "本回合运行中" : "本回合已结束（计时冻结）"}
                  >
                    {runningStages[selected] ? "▶ " : "⏹ "}
                    {formatElapsed(stageStartedAt[selected], clock, stageEndedAt[selected])}
                  </span>
                </>
              ) : null}
            </>
          ) : (
            <span>未选择阶段</span>
          )}
        </div>
        <div className="statusbar__right">
          {(() => {
            const pending = needsAttention.size;
            return pending > 0 ? (
              <span className="statusbar__pending" title="有阶段在等你处理">
                ⏳ {pending} 个需处理
              </span>
            ) : null;
          })()}
          <button
            type="button"
            className="statusbar__btn"
            disabled={!runningStages[selected]}
            onClick={() => void cancel()}
            title="停止当前阶段运行（Esc）"
          >
            ⏹ 停止
          </button>
        </div>
      </footer>
    </div>
  );
}
