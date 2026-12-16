/**
 * Transport 抽象：CoreClient 只依赖"一行一帧"的收发，不关心底层是 Wails 绑定
 * 还是测试里的内存管道。
 *
 * 这样做的原因：本机没有 GTK/WebKit 开发库，`wails build` 无法运行；
 * 但 UI 逻辑与契约完全可以在 jsdom 下验证。Wails 适配器单独放在 wails.ts。
 */
export interface Transport {
  /** 发送一行（不含换行符，由实现负责分帧）。 */
  send(line: string): void;
  /** 订阅收到的行；返回取消订阅函数。 */
  onLine(cb: (line: string) => void): () => void;
  /** 关闭传输。 */
  close(): void;
  /**
   * 订阅"传输已断开"（Core 进程退出 / 桥接断开）。
   *
   * 为什么必须有：没有这个通知时，Core 崩溃后前端**永远不知道**——
   * 所有请求只会静默超时，界面停在最后一帧，用户以为"系统在忙"。
   * 这是最糟的失效形态：看起来在工作，实际已经死了。
   *
   * 返回取消订阅函数。可选实现（内存传输不需要）。
   */
  onClose?(cb: (reason?: string) => void): () => void;
}

/** 内存传输：测试用，也用于"未连接 Core"的占位实现。 */
export class MemoryTransport implements Transport {
  readonly sent: string[] = [];
  private listeners = new Set<(line: string) => void>();
  closed = false;

  send(line: string): void {
    if (this.closed) {
      throw new Error("transport 已关闭");
    }
    this.sent.push(line);
  }

  onLine(cb: (line: string) => void): () => void {
    this.listeners.add(cb);
    return () => this.listeners.delete(cb);
  }

  /** 测试注入：模拟 Core 发来一行。 */
  push(line: string): void {
    for (const l of this.listeners) l(line);
  }

  close(): void {
    this.closed = true;
    this.listeners.clear();
  }
}
