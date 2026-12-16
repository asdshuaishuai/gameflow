// preload：把主进程的 IPC 包装成 `window.__GAMEFLOW_BRIDGE__`。
//
// 关键点：**接口与 Wails 壳完全一致**（send / onLine / close / onClose），
// 所以前端 `bridge/wails.ts` 一行都不用改——它只认这个全局对象，
// 不关心底下是 Wails 还是 Electron。这正是当初把传输抽象出来的价值。
//
// 安全：contextIsolation=true，渲染进程拿不到 node/ipcRenderer 原始对象，
// 只能通过这里白名单暴露的几个方法。

const { contextBridge, ipcRenderer } = require("electron");

const listeners = new Set();
const closeListeners = new Set();

// 主进程推来的每一行帧
ipcRenderer.on("core:line", (_e, line) => {
  for (const cb of listeners) {
    try {
      cb(line);
    } catch (err) {
      // 单个订阅者抛错不能拖垮其它订阅者（否则一个 UI bug 会让整个事件流断掉）
      console.error("[bridge] onLine 订阅者抛错:", err);
    }
  }
});

ipcRenderer.on("core:closed", (_e, reason) => {
  for (const cb of closeListeners) {
    try {
      cb(reason);
    } catch (err) {
      console.error("[bridge] onClose 订阅者抛错:", err);
    }
  }
});

contextBridge.exposeInMainWorld("__GAMEFLOW_BRIDGE__", {
  send: (line) => ipcRenderer.send("core:send", line),
  onLine: (cb) => {
    listeners.add(cb);
    return () => listeners.delete(cb);
  },
  onClose: (cb) => {
    closeListeners.add(cb);
    return () => closeListeners.delete(cb);
  },
  // Electron 里"关闭传输"没有对应动作（窗口关=整个 app 退出），
  // 提供空实现以满足接口；前端调用它不应崩溃。
  close: () => {},
  info: () => ipcRenderer.invoke("app:info"),
});
