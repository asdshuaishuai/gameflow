# 15 · 桌面壳：Electron

> 前几轮一直写着"桌面壳被 GTK/WebKit 阻塞"。第 119 轮改用 Electron 后**彻底解除**。
>
> 本文记录为什么换、怎么换、以及换的过程里抓到的三个真实前端 bug。

---

## 1. 为什么是 Electron

| 方案 | 障碍 |
|---|---|
| Wails | 需要 `gtk+-3.0` + `webkit2gtk-4.1` 开发库；本机 `pkg-config` 两者均缺失，且无 sudo |
| Electron | 自带 Chromium 与 Node，只要图形会话即可（本机 `DISPLAY=:0` 可用）|

代价是体积（约 235 MB 运行时），但对一个本地开发工具不是问题。

## 2. 架构

```
renderer (React, file://dist/index.html)
   ↕ window.__GAMEFLOW_BRIDGE__   ← preload.cjs 注入（contextIsolation）
main process (electron/main.cjs)
   ↕ child_process stdio（NDJSON 一行一帧）
gameflow-core
```

渲染进程**不直接**碰进程或文件：`nodeIntegration: false`、
`contextIsolation: true`，能力只经 preload 白名单暴露。

### 关键：接口与 Wails 完全一致

`src/bridge/desktop.ts` 只认 `window.__GAMEFLOW_BRIDGE__` 的四个方法
（`send` / `onLine` / `close` / `onClose`），**不关心底下是什么壳**。
这是第 60 轮把传输层抽出来的直接回报：换壳只改一个文件。

## 3. 三个必须记住的坑

### 坑一：`ELECTRON_RUN_AS_NODE=1`

本机的 DSH 会话环境里设了这个变量。它让 Electron **以纯 Node 模式运行**——
于是 `require("electron")` 返回的是**可执行文件路径字符串**，
`ipcMain` / `app` 全是 `undefined`，报 `Cannot read properties of undefined (reading 'on')`。

**启动脚本必须 `unset ELECTRON_RUN_AS_NODE`。**

### 坑二：`package.json` 的 `"type": "module"`

前端项目是 ESM（`"type": "module"`），Electron 主进程按 CommonJS 写会报
`require is not defined in ES module scope`。

**解法：主进程与 preload 用 `.cjs` 后缀**（`main.cjs` / `preload.cjs`），
显式声明 CommonJS。

### 坑三：Vite 产物用绝对路径 → 白屏

默认 `base: "/"` 生成 `src="/assets/index-xxx.js"`。
`file://` 协议下 `/assets/...` 解析到**文件系统根目录**，脚本 404，
React 挂不上——表现是**纯白屏，且没有任何控制台错误**。

**解法：`vite.config.ts` 设 `base: "./"`。**

## 4. 换壳过程抓到的三个真实前端 bug

这三个都是**只有真实客户端才会暴露**的：jsdom 单测、mock e2e 全部通过。

| # | 位置 | 症状 | 根因 |
|---|---|---|---|
| 1 | `UsagePanel.activeStages` | 打开就白屏 | `usage/summary` 的 `stages` 为 `null`，直接 `.filter()` |
| 2 | `CanvasView` | 初始化后白屏 | `artifacts/canvas` 的 `board.nodes/edges` 为 `null`，直接 `.length`/`.map` |
| 3 | `EvidenceCard` | 初始化后白屏 | `signoff/get` 的 `records` 为 `null`，直接 `.records.length` |

**共同点**：后端把空集合序列化成 JSON `null`，前端当 `[]` 用。

### 修法：两头都改

- **后端**：`nil` 切片 → 空数组（`canvas.Combine`、`signoffGet`）
- **前端**：所有可能为空的集合加 `?? []`（防御性，不能指望每个调用点都记得）

### 顺带加了 ErrorBoundary

React 19 的渲染错误**不冒泡到 `window.onerror`**，也不会触发 `console.error`——
整棵树直接卸载，界面纯白，DevTools 只有一句压缩后的
`Cannot read properties of null (reading 'length')`，连组件都看不出来。

加了 `RootErrorBoundary` 后：界面显示可读错误 + 组件栈，用户能复制反馈。

## 5. 真实交互验证

不是"看起来能跑"，而是**点真实按钮、走真实桥、打真实 Core、落真实磁盘**：

```
[autoclick] 已点击              ← 点了真实 DOM 按钮
→ gameflow/stages/01.json..10.json 全部创建
→ gameflow.yaml 已生成
→ stillHasInitBtn: false        ← "未初始化"面板消失，UI 正确响应
→ domLen: 773（正常界面，不再是 445 的错误页）
```

截图确认：左侧十阶段显示**磁盘上的真实文档名**，右侧证据卡显示签署条件清单。

## 6. 怎么跑

```bash
# 1) 构建 Core
go build -o .tmpbuild/core-electron ./cmd/gameflow-core
go build -o .tmpbuild/tools-electron ./cmd/gameflow-tools

# 2) 构建前端
cd frontend && pnpm build

# 3) 启动（注意 unset ELECTRON_RUN_AS_NODE）
cd frontend
unset ELECTRON_RUN_AS_NODE
GAMEFLOW_CORE_BIN=../.tmpbuild/core-electron \
GAMEFLOW_TOOLS_BIN=../.tmpbuild/tools-electron \
GAMEFLOW_PROJECT=/tmp/my-project \
node_modules/electron/dist/electron . --no-sandbox
```

开发态（热重载）：

```bash
cd frontend && pnpm dev:app     # vite + electron 并行
```

### 诊断环境变量

| 变量 | 作用 |
|---|---|
| `GAMEFLOW_PROJECT` | 项目目录（默认 userData/project） |
| `GAMEFLOW_CORE_BIN` / `GAMEFLOW_TOOLS_BIN` | 二进制路径覆盖 |
| `GAMEFLOW_SHOT` | 截图存到该路径（自动化验证用） |
| `GAMEFLOW_AUTOCLICK` | 启动后点击指定文本的按钮（交互验证用） |
| `GAMEFLOW_DEBUG_BRIDGE=1` | 把响应里值为 null 的字段打到控制台 |
