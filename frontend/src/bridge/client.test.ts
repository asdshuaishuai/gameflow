import { CoreClient, RpcErrorException } from "./client";
import { METHODS } from "./protocol";
import { MemoryTransport } from "./transport";

interface SentFrame {
  jsonrpc: string;
  id: number;
  method: string;
  params?: unknown;
}

function lastSent(t: MemoryTransport): SentFrame {
  const raw = t.sent[t.sent.length - 1];
  if (!raw) throw new Error("没有发出任何帧");
  return JSON.parse(raw) as SentFrame;
}

function reply(t: MemoryTransport, id: number, result: unknown): void {
  t.push(JSON.stringify({ jsonrpc: "2.0", id, result }));
}

function replyError(t: MemoryTransport, id: number, code: number, message: string): void {
  t.push(JSON.stringify({ jsonrpc: "2.0", id, error: { code, message } }));
}

function event(t: MemoryTransport, seq: number, params: unknown): void {
  t.push(JSON.stringify({ jsonrpc: "2.0", method: METHODS.event, seq, params }));
}

describe("CoreClient", () => {
  it("hello 发送约定的帧并解析结果", async () => {
    const t = new MemoryTransport();
    const c = new CoreClient(t);

    const p = c.hello("/tmp/p");
    const sent = lastSent(t);
    expect(sent.method).toBe(METHODS.hello);
    expect(sent.params).toMatchObject({ protocolVersion: 1, projectRoot: "/tmp/p" });

    reply(t, sent.id, {
      protocolVersion: 1,
      coreVersion: "0.1.0-m0",
      projectRoot: "/tmp/p",
      capabilities: ["agent.connect"],
      revision: 0,
    });

    await expect(p).resolves.toMatchObject({ protocolVersion: 1, revision: 0 });
  });

  it("并发请求按 id 关联，允许乱序返回", async () => {
    const t = new MemoryTransport();
    const c = new CoreClient(t);

    const p1 = c.stateGet();
    const id1 = lastSent(t).id;
    const p2 = c.command({ type: "ping" });
    const id2 = lastSent(t).id;

    // 故意先回第二个。
    reply(t, id2, { pong: true });
    reply(t, id1, { revision: 3, projectRoot: "/p", agents: [] });

    await expect(p2).resolves.toEqual({ pong: true });
    await expect(p1).resolves.toMatchObject({ revision: 3 });
  });

  it("错误帧以 RpcErrorException 拒绝", async () => {
    const t = new MemoryTransport();
    const c = new CoreClient(t);

    const p = c.command({ type: "agent/disconnect", id: "nope" });
    replyError(t, lastSent(t).id, -32601, "未知方法");
    await expect(p).rejects.toBeInstanceOf(RpcErrorException);
  });

  it("事件按 seq 去重并检测缺口", async () => {
    const t = new MemoryTransport();
    const gaps: Array<[number, number]> = [];
    const c = new CoreClient(t, { onSeqGap: (a, b) => gaps.push([a, b]) });

    const got: string[] = [];
    c.onEvent((e) => got.push(e.type));

    event(t, 1, { type: "agent.connected" });
    event(t, 2, { type: "agent.disconnected" });
    event(t, 2, { type: "agent.disconnected" }); // 重复，应忽略
    event(t, 5, { type: "agent.connected" }); // 缺口

    expect(got).toEqual(["agent.connected", "agent.disconnected", "agent.connected"]);
    expect(c.lastSeq).toBe(5);
    expect(gaps).toEqual([[3, 5]]);
  });

  it("超时后拒绝，迟到响应被忽略", async () => {
    vi.useFakeTimers();
    try {
      const t = new MemoryTransport();
      const c = new CoreClient(t, { timeoutMs: 1000 });
      const p = c.stateGet();

      vi.advanceTimersByTime(1001);
      await expect(p).rejects.toThrow(/超时/);

      // 迟到响应不应抛异常。
      expect(() => reply(t, lastSent(t).id, { revision: 1 })).not.toThrow();
    } finally {
      vi.useRealTimers();
    }
  });

  it("initProject 发送 project/init 命令", async () => {
    const t = new MemoryTransport();
    const c = new CoreClient(t);
    const p = c.initProject("代号 Demo");
    const sent = lastSent(t);
    expect(sent.method).toBe(METHODS.command);
    expect(sent.params).toMatchObject({ type: "project/init", name: "代号 Demo" });
    reply(t, sent.id, { projectRoot: "/p", configPath: "gameflow.yaml", createdStages: [1, 2], existingStages: [] });
    await expect(p).resolves.toMatchObject({ createdStages: [1, 2] });
  });

  it("close 后拒绝挂起请求并关闭传输", async () => {
    const t = new MemoryTransport();
    const c = new CoreClient(t);
    const p = c.stateGet();
    c.close();
    await expect(p).rejects.toThrow(/已关闭/);
    expect(t.closed).toBe(true);
    await expect(c.stateGet()).rejects.toThrow(/已关闭/);
  });
});

describe("CoreClient review 与 project 命令", () => {
  it("requestReview 发送 review/request", async () => {
    const t = new MemoryTransport();
    const c = new CoreClient(t);
    const p = c.requestReview(1, "mock");
    const sent = lastSent(t);
    expect(sent.params).toMatchObject({ type: "review/request", stageId: 1, agentId: "mock" });
    reply(t, sent.id, { reviewing: true, round: 1, transition: "T9" });
    await expect(p).resolves.toMatchObject({ reviewing: true, round: 1 });
  });
});
