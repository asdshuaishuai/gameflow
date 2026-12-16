import type { Transport } from "./transport";

/**
 * 桌面壳桥契约：**唯一**与具体桌面壳耦合的模块。
 *
 * 壳（Electron / Wails）负责启动 gameflow-core 子进程，并把两侧的 NDJSON 行
 * 原样转发到 window.__GAMEFLOW_BRIDGE__（docs/02 §2.3）。壳本身不持有领域状态。
 *
 * 当前实现是 Electron（`electron/main.js` + `preload.js`）：
 * Wails 需要 GTK/WebKit 开发库，本机装不上；Electron 自带 Chromium，
 * 只要能起图形会话就能跑。
 *
 * 接口刻意保持壳无关：移植到 Wails 或直接接 WebSocket 都只改这一个文件。
 */
export interface DesktopBridge {
  /** 把一行（不含换行）发给 Core。 */
  send(line: string): void;
  /** 订阅 Core 发来的行；返回取消订阅函数。 */
  onLine(cb: (line: string) => void): () => void;
  /** 关闭 Core（壳会等待优雅退出，超时后强杀）。 */
  close(): void;
  /** 订阅 Core 子进程退出（壳在进程结束时调用）。 */
  onClose?(cb: (reason?: string) => void): () => void;
  /** 壳自身信息（Electron 版本等），仅用于诊断展示。 */
  info?(): Promise<{ electron?: string; chrome?: string; node?: string }>;
}

declare global {
  interface Window {
    __GAMEFLOW_BRIDGE__?: DesktopBridge;
  }
}

export function createDesktopTransport(): Transport {
  const bridge = typeof window !== "undefined" ? window.__GAMEFLOW_BRIDGE__ : undefined;
  if (!bridge) {
    throw new Error(
      "未在桌面壳中运行：缺少 window.__GAMEFLOW_BRIDGE__。" +
        "开发请用 `pnpm dev:app`（Electron + Vite），或 `pnpm dev` 单独看界面。",
    );
  }
  return {
    send: (line) => bridge.send(line),
    onLine: (cb) => bridge.onLine(cb),
    close: () => bridge.close(),
    // 透传壳的退出通知（壳未实现时降级为"永不通知"，但不报错）
    onClose: bridge.onClose ? (cb) => bridge.onClose!(cb) : undefined,
  };
}
