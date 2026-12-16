/**
 * 对话流的纯推导：把 agent 领域事件折叠成可渲染的条目。
 *
 * 单独成文件的原因：流式合并（同一条消息的多个 chunk 拼接）是最容易写错的地方，
 * 放在纯函数里可以完全单测，不必渲染 DOM。
 */
import type { AgentEventPayload } from "../bridge/protocol";

export type ConvItem =
  | { kind: "message"; text: string }
  | { kind: "thought"; text: string }
  | { kind: "tool"; title: string; status: string }
  | { kind: "plan"; entries: string[] }
  | { kind: "notice"; text: string; severity: string }
  | { kind: "system"; text: string }
  /**
   * 编排卡片：把门禁 / 审查 / 签署这些**引擎事件**内联进对话流。
   *
   * 为什么要有（docs/05 §4.2）：对话流是界面的核心，它承载 agent 的
   * 全部过程，并把编排事件内联为**系统卡片**——用户看一条时间线就能
   * 明白"agent 做了什么、引擎判定如何、卡在哪"。
   * 如果门禁/审查只出现在右侧证据卡里，用户就得在两处之间来回对照。
   */
  | {
      kind: "orchestration";
      /** gate / review / signoff / stale / system / artifacts */
      stage: string;
      title: string;
      /** 单行结论，如 "L0 ✓ L1 ✗"、"PASS · 完整性 3" */
      summary: string;
      tone: "pass" | "fail" | "pending" | "info";
      /** 明细行（检查项 / 维度分 / 文件清单），默认折叠 */
      details?: string[];
      /** 卡片上的就地动作（不跳转、不弹窗，docs/05 I5）。 */
      actions?: OrchestrationAction[];
    };

/** 编排卡片上的就地动作。 */
export type OrchestrationAction = {
  id: string;
  label: string;
  /** 动作语义：上层据此分发（revise / sign / diagnose / review）。 */
  kind: "revise" | "sign" | "diagnose" | "review";
  /** 危险强度（二次确认等）。 */
  danger?: boolean;
};

/**
 * 追加一个领域事件，返回新数组（不修改入参）。
 *
 * - `agent_message_chunk`：拼接到"最后一条 message"上（流式）；中间出现别的类型则新起一条
 * - `agent_thought_chunk`：同理，但思考单独成条且默认折叠
 * - `tool_call` / `tool_call_update`：新起 tool 条目（M1 不做同 ID 合并）
 * - 未知类型：忽略（前向兼容，协议可能新增变体）
 */
/**
 * 追加一项。
 *
 * 为什么不用 `[...items, x]`：流式场景下这会复制整个数组（O(n)）。
 * 长会话（500+ turn、数千 chunk）累积成 O(n²) 的拷贝开销。
 * 这里用 slice 预分配 + 原地填充，拷贝量同样是 n 但少一层中间数组；
 * 真正的优化在 replaceLast（最常见的路径，历史不变长）。
 */
function appendItem(items: ConvItem[], item: ConvItem): ConvItem[] {
  const out = new Array<ConvItem>(items.length + 1);
  for (let i = 0; i < items.length; i++) out[i] = items[i]!;
  out[items.length] = item;
  return out;
}

/**
 * 替换最后一项（流式追加到上一条消息/思考时用）。
 *
 * 这是热路径：每个流式 chunk 都会走这里。用 slice + 单元素赋值，
 * 避免 `[...items.slice(0, -1), x]` 产生的两层数组分配。
 */
function replaceLast(items: ConvItem[], item: ConvItem): ConvItem[] {
  const n = items.length;
  if (n === 0) return [item];
  const out = new Array<ConvItem>(n);
  for (let i = 0; i < n - 1; i++) out[i] = items[i]!;
  out[n - 1] = item;
  return out;
}

export function appendEvent(items: ConvItem[], ev: AgentEventPayload): ConvItem[] {
  switch (ev.type) {
    case "agent_message_chunk": {
      const text = ev.text ?? "";
      if (!text) return items;
      const last = items[items.length - 1];
      if (last && last.kind === "message") {
        return replaceLast(items, { kind: "message", text: last.text + text });
      }
      return appendItem(items, { kind: "message", text });
    }
    case "agent_thought_chunk": {
      const text = ev.text ?? "";
      if (!text) return items;
      const last = items[items.length - 1];
      if (last && last.kind === "thought") {
        return replaceLast(items, { kind: "thought", text: last.text + text });
      }
      return appendItem(items, { kind: "thought", text });
    }
    case "tool_call": {
      const tc = ev.toolCall;
      if (!tc) return items;
      return [...items, { kind: "tool", title: tc.title || tc.id, status: tc.status }];
    }
    case "tool_call_update": {
      const tc = ev.toolCall;
      if (!tc) return items;
      return [...items, { kind: "tool", title: tc.title || tc.id, status: tc.status }];
    }
    case "plan": {
      const entries = (ev.plan ?? []).map((p) => p.content);
      return [...items, { kind: "plan", entries }];
    }
    case "notice": {
      return [...items, { kind: "notice", text: ev.text ?? "", severity: "" }];
    }
    default:
      return items;
  }
}

/** 便于测试与 UI 的稳定 key。 */
export function itemKey(item: ConvItem, index: number): string {
  return `${index}:${item.kind}`;
}

/**
 * 把一条**顶层编排事件**（core/event 的 gate.reported / review.completed /
 * signoff.signed 等，不是 agent.event 内部的 chunk）折叠成对话流卡片。
 *
 * 为什么需要它：`orchestrationCards` 是**拉取式**的（读当前门禁/审查/签署的
 * 状态各生成一张），它只能表达"现在是什么"，表达不了"什么时候发生、发生过几次"
 * ——返工两轮的门禁失败、连续两次审查，都会塌成一张卡。
 * 事件驱动的卡片按时间如实追加，与 agent 消息在同一条时间线上，这才是
 * docs/05 §4.2.1 想要的"过程即界面"。
 *
 * 返回 null 表示该事件不该进对话流（如纯状态刷新类）。
 */
export function orchestrationFromEvent(payload: {
  type?: string;
  stageId?: number;
  round?: number;
  verdict?: string;
  overall?: string;
  blocking?: string[];
  warnings?: string[];
  transition?: string;
  escalated?: boolean;
  reason?: string;
  message?: string;
  [k: string]: unknown;
}): ConvItem | null {
  const sid = payload.stageId;
  switch (payload.type) {
    case "gate.reported": {
      const pass = payload.overall === "pass";
      const na = payload.overall === "not_applicable";
      const tone: "pass" | "fail" | "pending" = pass ? "pass" : na ? "pending" : "fail";
      const details = [
        ...(payload.blocking ?? []).map((b) => `✗ ${b}`),
        ...(payload.warnings ?? []).map((w) => `⚠ ${w}`),
      ];
      return {
        kind: "orchestration",
        stage: "gate",
        title: `门禁 · 阶段 ${sid ?? "?"}`,
        summary: na ? "不适用" : pass ? "通过" : "未通过",
        tone,
        details,
        // 失败时可就地看诊断（不跳视图）。通过不需要动作。
        actions: tone === "fail" ? [{ id: "diagnose", label: "查看诊断", kind: "diagnose" }] : undefined,
      };
    }
    case "review.completed": {
      const pass = payload.verdict === "pass";
      return {
        kind: "orchestration",
        stage: "review",
        title: `审查 · 第 ${payload.round ?? "?"} 轮`,
        summary: String(payload.verdict ?? "").toUpperCase(),
        tone: pass ? "pass" : "fail",
        details: pass
          ? undefined
          : ["审查未通过，编排器会带结构化意见回灌产出者（自动返工）"],
        actions: pass
          ? [{ id: "go-sign", label: "去签署", kind: "sign" }]
          : [
              { id: "diagnose", label: "查看诊断", kind: "diagnose" },
              { id: "revise", label: "带意见返修", kind: "revise" },
            ],
      };
    }
    case "review.escalated":
      return {
        kind: "orchestration",
        stage: "review",
        title: `审查 · 阶段 ${sid ?? "?"} · 已升级人工`,
        summary: "需裁决",
        tone: "pending",
        details: [payload.message ?? payload.reason ?? "审查轮次已耗尽，请人工决定"],
        actions: [
          { id: "diagnose", label: "查看诊断", kind: "diagnose" },
          { id: "revise", label: "带意见返修", kind: "revise", danger: true },
        ],
      };
    case "signoff.signed":
      return {
        kind: "orchestration",
        stage: "signoff",
        title: `签署 · 阶段 ${sid ?? "?"}`,
        summary: "已签署",
        tone: "pass",
      };
    case "signoff.requested":
      return {
        kind: "orchestration",
        stage: "signoff",
        title: `签署 · 阶段 ${sid ?? "?"} · agent 请求签署`,
        summary: "待你核对",
        tone: "pending",
        details: ["产出者认为产出已就绪。请核对上方证据后签署（签署仍是你的动作）。"],
        actions: [{ id: "go-sign", label: "去核对并签署", kind: "sign" }],
      };
    case "signoff.revoked":
      return {
        kind: "orchestration",
        stage: "signoff",
        title: `签署 · 阶段 ${sid ?? "?"} · 已撤销`,
        summary: "需复核",
        tone: "pending",
        details: [payload.reason ?? "上游变更导致签署失效"],
      };
    case "stale.marked":
      return {
        kind: "orchestration",
        stage: "stale",
        title: `阶段 ${sid ?? "?"} 标记为过期`,
        summary: "⟳ 上游已变更",
        tone: "pending",
      };
    case "agent.disconnected":
      return {
        kind: "orchestration",
        stage: "system",
        title: "agent 已断开",
        summary: payload.message ? "中断" : "",
        tone: "fail",
        details: payload.message ? [String(payload.message)] : undefined,
      };
    default:
      return null;
  }
}
