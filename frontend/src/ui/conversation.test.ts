import { appendEvent, type ConvItem } from "./conversation";
import type { AgentEventPayload } from "../bridge/protocol";

describe("appendEvent", () => {
  it("流式消息拼接成同一条", () => {
    let items: ConvItem[] = [];
    items = appendEvent(items, { type: "agent_message_chunk", text: "你好" });
    items = appendEvent(items, { type: "agent_message_chunk", text: "，世界" });
    expect(items).toHaveLength(1);
    expect(items[0]).toEqual({ kind: "message", text: "你好，世界" });
  });

  it("思考与消息各自成条，不会互相吞并", () => {
    let items: ConvItem[] = [];
    items = appendEvent(items, { type: "agent_thought_chunk", text: "想一想" });
    items = appendEvent(items, { type: "agent_message_chunk", text: "答案" });
    items = appendEvent(items, { type: "agent_thought_chunk", text: "再想想" });
    expect(items.map((i) => i.kind)).toEqual(["thought", "message", "thought"]);
  });

  it("工具调用成条并带标题/状态", () => {
    const items = appendEvent([], {
      type: "tool_call",
      toolCall: { id: "call_1", title: "读文件", kind: "read", status: "pending" },
    });
    expect(items[0]).toEqual({ kind: "tool", title: "读文件", status: "pending" });
  });

  it("计划展开为条目列表", () => {
    const items = appendEvent([], {
      type: "plan",
      plan: [
        { content: "读 GDD", priority: "high", status: "pending" },
        { content: "写数值表", priority: "medium", status: "pending" },
      ],
    });
    expect(items[0]).toEqual({ kind: "plan", entries: ["读 GDD", "写数值表"] });
  });

  it("未知事件类型被忽略（前向兼容）", () => {
    const items = appendEvent([], { type: "compaction_update" } as AgentEventPayload);
    expect(items).toEqual([]);
  });

  it("空文本不产生条目", () => {
    expect(appendEvent([], { type: "agent_message_chunk", text: "" })).toEqual([]);
  });

  it("不修改入参数组", () => {
    const original: ConvItem[] = [{ kind: "message", text: "a" }];
    const next = appendEvent(original, { type: "agent_message_chunk", text: "b" });
    expect(original[0]).toEqual({ kind: "message", text: "a" });
    expect(next[0]).toEqual({ kind: "message", text: "ab" });
  });
});

import { orchestrationFromEvent } from "./conversation";

describe("orchestrationFromEvent（编排事件 → 对话流卡片）", () => {
  it("门禁通过 → pass 色调", () => {
    const c = orchestrationFromEvent({ type: "gate.reported", stageId: 4, overall: "pass" });
    expect(c).toMatchObject({ kind: "orchestration", stage: "gate", tone: "pass" });
  });

  it("门禁失败 → fail 色调并列出 blocking", () => {
    const c = orchestrationFromEvent({
      type: "gate.reported", stageId: 4, overall: "fail", blocking: ["s4.attr.parse"],
    });
    expect(c?.kind).toBe("orchestration");
    if (c?.kind === "orchestration") {
      expect(c.tone).toBe("fail");
      expect(c.details?.some((d) => d.includes("s4.attr.parse"))).toBe(true);
    }
  });

  it("门禁 not_applicable → pending 色调", () => {
    const c = orchestrationFromEvent({ type: "gate.reported", stageId: 4, overall: "not_applicable" });
    if (c?.kind === "orchestration") expect(c.tone).toBe("pending");
  });

  it("审查失败 → fail 并提示自动返工", () => {
    const c = orchestrationFromEvent({ type: "review.completed", stageId: 4, verdict: "fail", round: 1 });
    if (c?.kind === "orchestration") {
      expect(c.tone).toBe("fail");
      expect(c.title).toContain("第 1 轮");
    }
  });

  it("审查升级 → pending 且带裁决提示", () => {
    const c = orchestrationFromEvent({ type: "review.escalated", stageId: 4 });
    if (c?.kind === "orchestration") {
      expect(c.tone).toBe("pending");
      expect(c.summary).toBe("需裁决");
    }
  });

  it("签署与撤销各自成像", () => {
    expect(orchestrationFromEvent({ type: "signoff.signed", stageId: 2 })?.kind).toBe("orchestration");
    const revoked = orchestrationFromEvent({ type: "signoff.revoked", stageId: 2 });
    if (revoked?.kind === "orchestration") expect(revoked.tone).toBe("pending");
  });

  it("无关事件返回 null", () => {
    expect(orchestrationFromEvent({ type: "stage.transition" })).toBeNull();
    expect(orchestrationFromEvent({ type: "agent.usage" })).toBeNull();
  });
});
