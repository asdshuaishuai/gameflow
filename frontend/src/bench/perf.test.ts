import { describe, it, expect } from "vitest";
import { appendEvent, type ConvItem } from "../ui/conversation";
import { positionNodes, relatedNodeIDs } from "../ui/CanvasView";
import { frameAt, onionFrames } from "../ui/frameInspector";
import type { CanvasCombined } from "../bridge/protocol";

/**
 * 性能基准（docs/07 M5 验收：**无 >100ms 主线程阻塞**）。
 *
 * 三个场景对应文档点名的：长会话 500 turn、大画布 2000 节点、长动画。
 * 测的是"单次渲染所需的主线程计算"，不含 React 渲染开销。
 *
 * 除了绝对预算，还有**规模敏感性**断言——绝对耗时受机器影响大，
 * 但"随规模增长的速度"能可靠暴露 O(n²) 这类算法问题。
 */

const BUDGET_MS = 100;

function timeIt(fn: () => void, iterations = 1): number {
  const t0 = performance.now();
  for (let i = 0; i < iterations; i++) fn();
  return (performance.now() - t0) / iterations;
}

/**
 * 取多轮中的**最小值**，用于"两个规模比值"这类抖动敏感的断言。
 *
 * 为什么需要：单次计时会被 GC、其它进程、CI 并发调度影响——
 * 实测在跑 Electron 的同时跑测试，这个用例会随机失败（反复出现）。
 * 最小值代表"最干净的一次执行"，比平均值或单次更稳定地反映算法复杂度。
 */
function bestOf(rounds: number, fn: () => number): number {
  let best = Infinity;
  for (let i = 0; i < rounds; i++) best = Math.min(best, fn());
  return best;
}

function mkCanvas(nodeCount: number): CanvasCombined {
  const id = (i: number) => `01HZ3K8N9VXQ2R7M4T6B8C0${String(i).padStart(3, "0")}`;
  const nodes = Array.from({ length: nodeCount }, (_, i) => ({
    id: id(i),
    type: "image" as const,
    title: `节点${i}`,
    ref: `context/07_素材/n${i}.png`,
    upstream: i > 0 ? [id(i - 1)] : [],
  }));
  return {
    board: { schemaVersion: 1, revision: 1, id: "b", title: "大画布", nodes, edges: [] },
    layout: {
      schemaVersion: 1, revision: 1, boardId: "b",
      nodes: Object.fromEntries(nodes.map((n, i) => [n.id, { x: (i % 50) * 200, y: Math.floor(i / 50) * 160 }])),
      viewport: { x: 0, y: 0, zoom: 1 },
    },
    stale: [],
    missingRefs: [],
  };
}

function toolItem(i: number): Parameters<typeof appendEvent>[1] {
  return { type: "tool_call", toolCall: { id: `c${i}`, title: "t", status: "s", kind: "other" } };
}

/** 造一个 n 项的历史。 */
function history(n: number): ConvItem[] {
  let items: ConvItem[] = [];
  for (let i = 0; i < n; i++) items = appendEvent(items, toolItem(i));
  return items;
}

describe("长会话：流式追加", () => {
  it("500 turn（约 1000 项）历史下追加在预算内", () => {
    const items = history(1000);
    const ms = timeIt(() => {
      appendEvent(items, { type: "agent_message_chunk", text: "新内容" });
    }, 50);
    expect(ms).toBeLessThan(BUDGET_MS);
  });

  it("追加开销不随历史线性恶化（O(n²) 守卫）", () => {
    // 4000 项 vs 1000 项：如果每次追加都拷贝整个数组，耗时会接近 4 倍。
    // 优化后单次追加仍是 O(n) 数组复制，但常数小；这里给 8 倍宽容度，
    // 只用来抓"意外引入 O(n²)"（如每项都 filter 全表）。
    const small = history(1000);
    const large = history(4000);
    const tSmall = bestOf(5, () =>
      timeIt(() => {
        for (let i = 0; i < 200; i++) appendEvent(small, { type: "agent_message_chunk", text: "x" });
      }),
    );
    const tLarge = bestOf(5, () =>
      timeIt(() => {
        for (let i = 0; i < 200; i++) appendEvent(large, { type: "agent_message_chunk", text: "x" });
      }),
    );
    // 下限取 1ms：tSmall 若只有 0.05ms，计时器量化误差就能让比值翻十倍，
    // 断言会随机失败（实测在负载下反复出现）。1ms 够大到稳住比值，
    // 又远小于 tLarge 的典型值（~1-3ms），不影响抓 O(n²)。
    expect(tLarge).toBeLessThan(Math.max(tSmall, 1) * 8);
  });

  it("冷启动重放 500 turn 在预算内", () => {
    const ms = timeIt(() => {
      let items: ConvItem[] = [];
      for (let t = 0; t < 500; t++) {
        items = appendEvent(items, { type: "agent_message_chunk", text: `turn${t}` });
      }
    });
    expect(ms).toBeLessThan(BUDGET_MS);
  });

  it("流式追加正确合并到上一条消息（优化不能改变语义）", () => {
    let items: ConvItem[] = [];
    items = appendEvent(items, { type: "agent_message_chunk", text: "你" });
    items = appendEvent(items, { type: "agent_message_chunk", text: "好" });
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({ kind: "message", text: "你好" });
  });

  it("工具调用会打断合并", () => {
    let items: ConvItem[] = [];
    items = appendEvent(items, { type: "agent_message_chunk", text: "a" });
    items = appendEvent(items, toolItem(1));
    items = appendEvent(items, { type: "agent_message_chunk", text: "b" });
    expect(items).toHaveLength(3);
  });

  it("不修改入参数组（不可变更新）", () => {
    const items = history(3);
    const snapshot = [...items];
    appendEvent(items, { type: "agent_message_chunk", text: "x" });
    expect(items).toEqual(snapshot);
  });
});

describe("大画布：2000 节点", () => {
  const data = mkCanvas(2000);

  it("positionNodes 在预算内", () => {
    expect(timeIt(() => positionNodes(data))).toBeLessThan(BUDGET_MS);
  });

  it("relatedNodeIDs 在预算内", () => {
    expect(timeIt(() => relatedNodeIDs(data.board.nodes, data.board.nodes[0]!.id))).toBeLessThan(BUDGET_MS);
  });

  it("结果是正确的（不是靠偷工减料变快）", () => {
    expect(positionNodes(data)).toHaveLength(2000);
    const related = relatedNodeIDs(data.board.nodes, data.board.nodes[0]!.id);
    expect(related.has(data.board.nodes[1]!.id)).toBe(true);
  });

  it("规模翻倍时耗时不爆炸", () => {
    const small = mkCanvas(500);
    const large = mkCanvas(2000);
    // 同"追加开销"用例：小规模计时低于 1ms 时量化误差会放大比值，
    // 取多轮最小值 + 1ms 下限，让它只对真正的复杂度恶化报警。
    const tSmall = bestOf(5, () => timeIt(() => positionNodes(small), 3));
    const tLarge = bestOf(5, () => timeIt(() => positionNodes(large), 3));
    expect(tLarge).toBeLessThan(Math.max(tSmall, 1) * 12);
  });
});

describe("长动画", () => {
  const anim = {
    id: "a", character: "C", state: "walk",
    frames: Array.from({ length: 200 }, (_, i) => `f${i}.png`),
    fps: 12, loop: true,
  };

  it("200 帧动画的帧索引计算在预算内", () => {
    expect(timeIt(() => {
      for (let t = 0; t < 1000; t++) frameAt(anim, t * 10);
    })).toBeLessThan(BUDGET_MS);
  });

  it("洋葱皮计算在预算内", () => {
    expect(timeIt(() => {
      for (let i = 0; i < 1000; i++) onionFrames(i % 200, 200, 3, true);
    })).toBeLessThan(BUDGET_MS);
  });
});
