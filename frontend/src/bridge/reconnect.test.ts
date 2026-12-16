import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { CoreClient } from "./client";
import type { Transport } from "./transport";

const here = dirname(fileURLToPath(import.meta.url));

/**
 * 断线感知的守护（第 74 轮）。
 *
 * 缺陷：Transport 接口原本没有"连接已断开"的通知机制。
 * Core 进程崩溃或桥接断掉时，前端**永远不知道**——
 * 所有请求只是静默超时（15 秒），界面停在最后一帧，
 * 用户以为"系统在忙"。
 *
 * 这是最糟的失效形态：看起来在工作，实际已经死了。
 */

/** 可手动触发断线的测试传输。 */
class FakeTransport implements Transport {
  sent: string[] = [];
  private lineCbs: ((line: string) => void)[] = [];
  private closeCbs: ((reason?: string) => void)[] = [];
  closed = false;

  send(line: string): void {
    this.sent.push(line);
  }
  onLine(cb: (line: string) => void): () => void {
    this.lineCbs.push(cb);
    return () => {
      this.lineCbs = this.lineCbs.filter((c) => c !== cb);
    };
  }
  close(): void {
    this.closed = true;
  }
  onClose(cb: (reason?: string) => void): () => void {
    this.closeCbs.push(cb);
    return () => {
      this.closeCbs = this.closeCbs.filter((c) => c !== cb);
    };
  }

  /** 模拟 Core 进程退出。 */
  simulateCoreExit(reason = "core 进程已退出"): void {
    for (const cb of [...this.closeCbs]) cb(reason);
  }
}

describe("断线感知", () => {
  it("初始状态未断开", () => {
    const client = new CoreClient(new FakeTransport());
    expect(client.isClosed).toBe(false);
    expect(client.closedReason).toBeUndefined();
  });

  it("Core 退出后标记为已断开", () => {
    const t = new FakeTransport();
    const client = new CoreClient(t);
    t.simulateCoreExit("core 崩溃");
    expect(client.isClosed).toBe(true);
    expect(client.closedReason).toBe("core 崩溃");
  });

  it("断开时拒绝所有在途请求（不等超时）", async () => {
    const t = new FakeTransport();
    const client = new CoreClient(t, { timeoutMs: 60_000 });
    // 发一个请求（永不响应）
    const pending = client.stateGet();
    t.simulateCoreExit("core 崩溃");
    // 应立即 reject，而不是等 60 秒
    await expect(pending).rejects.toThrow(/core 崩溃/);
  });

  it("断开后新请求立即失败", async () => {
    const t = new FakeTransport();
    const client = new CoreClient(t);
    t.simulateCoreExit();
    const start = Date.now();
    await expect(client.stateGet()).rejects.toThrow();
    // 必须远快于任何超时设置
    expect(Date.now() - start).toBeLessThan(1000);
  });

  it("onClosed 订阅者收到通知（含已断开时的补发）", () => {
    const t = new FakeTransport();
    const client = new CoreClient(t);
    const seen: (string | undefined)[] = [];
    client.onClosed((r) => seen.push(r));
    t.simulateCoreExit("断了");
    expect(seen).toEqual(["断了"]);

    // 断开之后才订阅，应立即补发一次（避免 UI 挂载晚于断线）
    const late: (string | undefined)[] = [];
    client.onClosed((r) => late.push(r));
    expect(late).toEqual(["断了"]);
  });

  it("重复断线是幂等的（只通知一次）", () => {
    const t = new FakeTransport();
    const client = new CoreClient(t);
    let count = 0;
    client.onClosed(() => count++);
    t.simulateCoreExit("第一次");
    t.simulateCoreExit("第二次");
    expect(count).toBe(1);
    expect(client.closedReason).toBe("第一次");
  });

  it("没有 onClose 的传输不报错（向后兼容内存传输）", () => {
    const t: Transport = {
      send: () => {},
      onLine: () => () => {},
      close: () => {},
      // 故意不实现 onClose
    };
    expect(() => new CoreClient(t)).not.toThrow();
  });

  it("主动 close() 也走同一套断线语义", async () => {
    const t = new FakeTransport();
    const client = new CoreClient(t);
    const pending = client.stateGet();
    client.close();
    expect(client.isClosed).toBe(true);
    await expect(pending).rejects.toThrow();
    expect(t.closed).toBe(true);
  });
});

describe("断线提示的 UI 接入", () => {
  const app = readFileSync(join(here, "../App.tsx"), "utf8");
  const css = readFileSync(join(here, "../styles.css"), "utf8");

  it("App 订阅 onClosed", () => {
    expect(app).toContain("c.onClosed(");
    expect(app).toContain("setCoreClosed");
  });

  it("断线时渲染显著提示（不只是 console）", () => {
    expect(app).toMatch(/coreClosed \? \(/);
    expect(app).toContain("核心已断开");
  });

  it("提示带 title（悬停可见具体原因）", () => {
    expect(app).toMatch(/title=\{coreClosed\}/);
  });

  it("断线提示用红色（与'系统不可用'对应，区别于琥珀色的'需用户处理'）", () => {
    expect(css).toMatch(/\.topbar__err[\s\S]{0,120}var\(--err\)/);
  });
});
