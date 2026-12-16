/**
 * 通知系统（docs/05 §9，取代 alert）。
 *
 * 四级通知，行为不同——这是设计的核心，不能简化成一个 toast：
 *
 * | 级别   | 呈现                | 持续     |
 * |--------|---------------------|----------|
 * | info   | toast               | 4s 自动  |
 * | notice | toast + 状态栏计数   | 需点击   |
 * | action | 通知中心 + 角标 + 琥珀点 | 直到处理 |
 * | error  | 对话流系统卡 + 通知中心 | 直到处理 |
 *
 * 铁律：**永远不用模态框**（I9）。通知必须可忽略、可堆叠、不打断。
 */

export type NotifyLevel = "info" | "notice" | "action" | "error";

export interface Notification {
  id: string;
  level: NotifyLevel;
  title: string;
  detail?: string;
  /** 关联的阶段（用于导航角标）。 */
  stageId?: number;
  /** 创建时间（毫秒）。 */
  at: number;
  /** 是否已被用户确认（notice 点击后 / action 处理后）。 */
  acked?: boolean;
  /** 可选的行动指令（给命令面板用）。 */
  actionLabel?: string;
}

/** 各级别的自动消失时长（毫秒）；0 表示不自动消失。 */
export function autoDismissMs(level: NotifyLevel): number {
  switch (level) {
    case "info":
      return 4000;
    case "notice":
      return 0; // 需点击
    case "action":
    case "error":
      return 0; // 直到处理
  }
}

/** 是否进入通知中心（action 与 error 才进）。 */
export function goesToCenter(level: NotifyLevel): boolean {
  return level === "action" || level === "error";
}

/** 是否让状态栏显示琥珀点（有需处理项）。 */
export function showsStatusDot(list: Notification[]): boolean {
  return list.some((n) => !n.acked && n.level === "action");
}

/** 未确认的"需处理"数量（状态栏计数）。 */
export function pendingActionCount(list: Notification[]): number {
  return list.filter((n) => !n.acked && n.level === "action").length;
}

/** 未确认的"注意"数量。 */
export function pendingNoticeCount(list: Notification[]): number {
  return list.filter((n) => !n.acked && n.level === "notice").length;
}

/** 通知中心内容：action + error，未确认优先，同类按时间倒序。 */
export function centerItems(list: Notification[]): Notification[] {
  return list
    .filter((n) => goesToCenter(n.level))
    .sort((a, b) => {
      if (Boolean(a.acked) !== Boolean(b.acked)) return a.acked ? 1 : -1;
      return b.at - a.at;
    });
}

/** 各阶段的未读角标（来自 action 级通知）。 */
export function stageBadges(list: Notification[]): Record<number, number> {
  const out: Record<number, number> = {};
  for (const n of list) {
    if (n.stageId == null || n.acked || n.level !== "action") continue;
    out[n.stageId] = (out[n.stageId] ?? 0) + 1;
  }
  return out;
}

/**
 * 加入一条通知。同一 id 已存在时替换（避免重复刷屏）。
 *
 * 这是纯函数：返回新数组，不修改入参（便于 React 的不可变更新）。
 */
export function addNotification(list: Notification[], n: Notification, max = 100): Notification[] {
  const filtered = list.filter((x) => x.id !== n.id);
  const next = [n, ...filtered];
  // 上限保护：超出时丢最旧的非 action/error 项
  if (next.length <= max) return next;
  const keep: Notification[] = [];
  for (const item of next) {
    if (keep.length >= max) break;
    keep.push(item);
  }
  return keep;
}

/** 确认一条通知。 */
export function ackNotification(list: Notification[], id: string): Notification[] {
  return list.map((n) => (n.id === id ? { ...n, acked: true } : n));
}

/** 全部确认（"全部已读"）。 */
export function ackAll(list: Notification[]): Notification[] {
  return list.map((n) => ({ ...n, acked: true }));
}

/** 移除已自动消失的 info（按当前时间）。 */
export function pruneExpired(list: Notification[], now: number): Notification[] {
  return list.filter((n) => {
    const ttl = autoDismissMs(n.level);
    if (ttl === 0) return true;
    return now - n.at < ttl;
  });
}

/** 从 Core 事件推导通知（集中在这里，避免各处各写一套）。 */
export function notificationFromEvent(payload: {
  type?: string;
  stageId?: number;
  verdict?: string;
  overall?: string;
  blocking?: string[];
  message?: string;
  reason?: string;
  permissionId?: number;
  [k: string]: unknown;
}): Notification | null {
  const at = Date.now();
  const id = `${payload.type}-${payload.stageId ?? ""}-${at}`;
  switch (payload.type) {
    case "signoff.signed":
      return { id, level: "info", title: `阶段 ${payload.stageId} 已签署`, at };
    case "signoff.requested":
      // 产出者声明"我这边好了，请人来看"——这是**轮到你了**，用 action 级。
      return {
        id,
        level: "action",
        title: `阶段 ${payload.stageId} 请求你签署`,
        detail: "agent 认为产出已就绪，请核对证据后签署",
        stageId: payload.stageId,
        at,
        actionLabel: "去核对",
      };
    case "gate.reported":
      if (payload.overall === "pass") {
        return { id, level: "info", title: `阶段 ${payload.stageId} 门禁通过`, at };
      }
      return {
        id,
        level: "notice",
        title: `阶段 ${payload.stageId} 门禁未通过`,
        detail: (payload.blocking ?? []).join("、"),
        stageId: payload.stageId,
        at,
      };
    case "review.completed":
      if (payload.verdict === "fail") {
        return {
          id,
          level: "notice",
          title: `阶段 ${payload.stageId} 审查未通过`,
          detail: "会自动带意见返工",
          stageId: payload.stageId,
          at,
        };
      }
      return {
        id,
        level: "action",
        title: `阶段 ${payload.stageId} 审查通过，等你签署`,
        stageId: payload.stageId,
        at,
        actionLabel: "去签署",
      };
    case "review.escalated":
      return {
        id,
        level: "action",
        title: `阶段 ${payload.stageId} 需要人工裁决`,
        detail: payload.message ?? "审查轮次已耗尽",
        stageId: payload.stageId,
        at,
        actionLabel: "查看证据",
      };
    case "agent.permission":
      return {
        id,
        level: "action",
        title: `agent 请求权限（阶段 ${payload.stageId}）`,
        stageId: payload.stageId,
        at,
        actionLabel: "去处理",
      };
    case "agent.disconnected":
      return {
        id,
        level: "error",
        title: "agent 已断开",
        detail: payload.message ?? "可尝试重连并恢复会话",
        stageId: payload.stageId,
        at,
      };
    case "gate.error":
      return {
        id,
        level: "error",
        title: `阶段 ${payload.stageId} 门禁执行异常`,
        detail: payload.message,
        stageId: payload.stageId,
        at,
      };
    case "milestone.stopped":
      return {
        id,
        level: payload.reason === "needs_signoff" ? "action" : "notice",
        title: `运行到里程碑已停下（${payload.reason}）`,
        detail: payload.message,
        at,
      };
  }
  return null;
}
