// Electron 主进程：启动 gameflow-core 并把它的 stdio 桥接给渲染进程。
//
// 为什么用 Electron 而不是 Wails：Wails 需要 GTK/WebKit 开发库，
// 本机装不上；Electron 自带 Chromium，只要有 X/Wayland 或 xvfb 就能跑。
//
// 架构（与 docs/02 §3.5 一致）：
//   renderer (React)
//     ↕ window.__GAMEFLOW_BRIDGE__  (preload 注入)
//   main process
//     ↕ child_process stdio (NDJSON 一行一帧)
//   gameflow-core
//
// 渲染进程**不直接**碰进程或文件，全部经 IPC 转发——安全边界清晰。

const { app, BrowserWindow, ipcMain, dialog } = require("electron");
const { spawn } = require("node:child_process");
const path = require("node:path");
const readline = require("node:readline");

/** @type {import('node:child_process').ChildProcess | null} */
let coreProc = null;
/** @type {BrowserWindow | null} */
let win = null;

// —— Core 进程管理 ——

/**
 * 解析 Core 可执行文件路径。
 *
 * 开发态：仓库根的 .tmpbuild/ 或 dist/；打包态：resources 目录。
 * 找不到就报错而不是静默降级——"没 Core 的界面"是最糟的失效形态。
 */
function resolveCoreBin() {
  const candidates = [
    process.env.GAMEFLOW_CORE_BIN,
    path.join(process.resourcesPath ?? "", "core", "gameflow-core"),
    path.join(__dirname, "..", "..", ".tmpbuild", "core-electron"),
    path.join(__dirname, "..", "..", "dist", `gameflow-core-${process.env.GAMEFLOW_VERSION ?? "0.1.0"}-linux-amd64`),
  ].filter(Boolean);
  for (const c of candidates) {
    try {
      if (require("node:fs").existsSync(c)) return c;
    } catch {
      /* 忽略探测失败 */
    }
  }
  return null;
}

function resolveToolsBin() {
  const candidates = [
    process.env.GAMEFLOW_TOOLS_BIN,
    path.join(process.resourcesPath ?? "", "core", "gameflow-tools"),
    path.join(__dirname, "..", "..", ".tmpbuild", "tools-electron"),
    path.join(__dirname, "..", "..", "dist", `gameflow-tools-${process.env.GAMEFLOW_VERSION ?? "0.1.0"}-linux-amd64`),
  ].filter(Boolean);
  for (const c of candidates) {
    try {
      if (require("node:fs").existsSync(c)) return c;
    } catch {
      /* 忽略 */
    }
  }
  return null;
}

function startCore() {
  const bin = resolveCoreBin();
  if (!bin) {
    fail("找不到 gameflow-core 可执行文件。请在仓库根执行：\n  go build -o .tmpbuild/core-electron ./cmd/gameflow-core");
    return;
  }
  const project = process.env.GAMEFLOW_PROJECT ?? path.join(app.getPath("userData"), "project");
  require("node:fs").mkdirSync(project, { recursive: true });

  const args = ["--project", project];
  const tools = resolveToolsBin();
  if (tools) args.push("--tools-bin", tools);

  coreProc = spawn(bin, args, { stdio: ["pipe", "pipe", "pipe"] });

  const rl = readline.createInterface({ input: coreProc.stdout });
  rl.on("line", (line) => {
    if (line.trim() === "") return;
    win?.webContents.send("core:line", line);
  });

  // Core 的诊断输出透出到主进程日志，便于排查
  readline.createInterface({ input: coreProc.stderr }).on("line", (l) => {
    console.error("[core]", l);
  });

  coreProc.on("exit", (code, signal) => {
    coreProc = null;
    // **必须通知渲染进程**：没有这个通知时，Core 崩溃后界面会停在最后一帧，
    // 用户以为"系统在忙"，实际已经死了——这是最糟的失效形态。
    win?.webContents.send("core:closed", `Core 已退出（code=${code ?? "-"} signal=${signal ?? "-"}）`);
  });

  coreProc.on("error", (err) => {
    fail(`启动 Core 失败: ${err.message}`);
  });

  app.on("before-quit", () => {
    try {
      coreProc?.kill();
    } catch {
      /* 忽略 */
    }
  });

  console.log("[bridge] Core 已启动:", bin, args.join(" "));
}

function fail(message) {
  dialog.showErrorBox("GameFlow 启动失败", message);
  win?.webContents.send("core:closed", message);
}

// —— IPC 通道 ——

ipcMain.on("core:send", (_e, line) => {
  if (!coreProc?.stdin?.writable) return;
  coreProc.stdin.write(line + "\n");
});

ipcMain.handle("app:info", () => ({
  electron: process.versions.electron,
  chrome: process.versions.chrome,
  node: process.versions.node,
}));

// —— 窗口 ——

function createWindow() {
  win = new BrowserWindow({
    width: 1440,
    height: 900,
    minWidth: 1024,
    minHeight: 700,
    title: "GameFlow",
    backgroundColor: "#0f1115",
    show: false,
    webPreferences: {
      preload: path.join(__dirname, "preload.cjs"),
      // 渲染进程不能直接访问 node——所有能力经 preload 白名单暴露。
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: false,
    },
  });

  win.once("ready-to-show", () => win?.show());

  const devUrl = process.env.GAMEFLOW_DEV_URL;
  if (devUrl) {
    void win.loadURL(devUrl);
    win.webContents.openDevTools({ mode: "detach" });
  } else {
    // 开发态下 Electron 会缓存 file:// 资源，改了 CSS 重新构建后
    // 页面仍加载旧产物——表现为"改了没效果"，极难察觉（实测踩到）。
    // 加一段查询串强制不复用缓存。
    void win.loadFile(path.join(__dirname, "..", "dist", "index.html"), {
      query: process.env.GAMEFLOW_NO_CACHE ? { t: String(Date.now()) } : undefined,
    });
  }
}

app.whenReady().then(() => {
  startCore();
  createWindow();

  // 把渲染进程的控制台输出透到主进程——否则"白屏"时完全看不到前端报错。
  if (win) {
    // 新版 Electron 签名是 (event, details)，旧版是 (event, level, message, line, source)。
    // 两种都兼容：console-message 是排查白屏的唯一线索，不能因为签名变了就静默失效。
    win.webContents.on("console-message", (...args) => {
      const d = args[1];
      if (d && typeof d === "object" && "message" in d) {
        console.log(`[renderer:${d.level}] ${d.message} (${d.sourceId}:${d.lineNumber})`);
      } else {
        console.log(`[renderer:${args[1]}] ${args[2]} (${args[4]}:${args[3]})`);
      }
    });
    win.webContents.on("did-fail-load", (_e, code, desc) => {
      console.error("[renderer] 加载失败:", code, desc);
    });
    win.webContents.on("did-finish-load", () => {
      console.log("[renderer] 页面加载完成");
      // 启动自检：把渲染后的可见文本抓出来，白屏/报错时能立刻看到。
      // 先注入错误堆栈捕获，再等一会读结果——报错只给"第9行"这种压缩位置，
      // 没有堆栈根本定位不到源码行。
      void win?.webContents
        .executeJavaScript(`(() => {
           window.__GF_ERRORS__ = [];
           window.__GF_DEBUG__ = ${process.env.GAMEFLOW_DEBUG_BRIDGE ? "true" : "false"};
           // React 内部渲染错误不会冒泡到 window.onerror，
           // 而是 console.error —— 必须一起劫持，否则永远拿不到堆栈。
           const origErr = console.error.bind(console);
           console.error = (...a) => {
             const s = a.map(x => (x && x.stack) ? x.stack : String(x)).join(" ");
             window.__GF_ERRORS__.push({ msg: "console.error: " + s.slice(0, 400), stack: [] });
             origErr(...a);
           };
           window.addEventListener("error", (e) => {
             window.__GF_ERRORS__.push({
               msg: String(e.message),
               stack: (e.error && e.error.stack || "").split("\\n").slice(0,10),
             });
           });
           window.addEventListener("unhandledrejection", (e) => {
             window.__GF_ERRORS__.push({msg: "unhandledrejection: " + String(e.reason),
                                        stack: []});
           });
           return true;
         })()`)
        .catch(() => {});
      setTimeout(() => {
        // 截图：把实际渲染结果存成 PNG，用于人工确认界面效果
        // （自动化断言只能证明"有内容"，看不出"好不好看"）。
        void win?.webContents
          .executeJavaScript("JSON.stringify(window.__GF_ERRORS__ || [])")
          .then((e) => console.log("[renderer:errors]", e))
          .catch(() => {});
        void win?.webContents
          .executeJavaScript("document.body.innerText.slice(0, 1200)")
          .then((txt) => console.log("[renderer:dom]", JSON.stringify(txt)))
          .catch((e) => console.error("[renderer:dom] 抓取失败", e));
        void win?.webContents
          .executeJavaScript("Boolean(window.__GAMEFLOW_BRIDGE__)")
          .then((has) => console.log("[renderer:bridge]", has))
          .catch(() => {});
        void win?.webContents
          .executeJavaScript(`(() => {
             const el = document.getElementById("root");
             return JSON.stringify({
               rootChildren: el ? el.children.length : -1,
               rootHTML: el ? el.innerHTML.slice(0, 200) : null,
               scripts: [...document.scripts].map(s => s.src.split("/").pop()),
               url: location.href,
             });
           })()`)
          .then((info) => console.log("[renderer:root]", info))
          .catch(() => {});
        // —— 自动化交互（仅在 GAMEFLOW_AUTOCLICK 指定按钮文本时启用）——
        // 这是**真实交互验证**：点真实 DOM → 走真实桥 → 打真实 Core → 落真实磁盘。
        // 单测和 jsdom 都替代不了这一步。
        // 截图独立于交互：只要设了 GAMEFLOW_SHOT 就拍，方便只看不点时也留证。
        // 画布节点尺寸自查：改了 CSS 却看不到变化时，先确认 DOM 真实取值。
        if (process.env.GAMEFLOW_DEBUG_CANVAS) {
          setTimeout(() => {
            void win?.webContents
              .executeJavaScript(`(() => {
                 const n = document.querySelector(".cv__node");
                 if (!n) return "无 .cv__node";
                 const rect = n.getBoundingClientRect();
                 const surf = document.querySelector(".cv__surface");
                 const srect = surf ? surf.getBoundingClientRect() : null;
                 const cs = getComputedStyle(n);
                 return JSON.stringify({
                   inlineW: n.style.width, inlineH: n.style.height,
                   computedW: cs.width, computedH: cs.height,
                   minW: cs.minWidth, position: cs.position,
                   count: document.querySelectorAll(".cv__node").length,
                   edges: document.querySelectorAll(".cv__edge").length,
                   nodeRect: [Math.round(rect.width), Math.round(rect.height)],
                   surfaceW: srect ? Math.round(srect.width) : null,
                   surfaceScrollW: surf ? surf.scrollWidth : null,
                   svgRect: (() => {
                     const s = document.querySelector(".cv__edges");
                     if (!s) return null;
                     const r = s.getBoundingClientRect();
                     return [Math.round(r.width), Math.round(r.height)];
                   })(),
                   firstPathD: document.querySelector(".cv__edge path")?.getAttribute("d")?.slice(0, 60),
                   pathCount: document.querySelectorAll(".cv__edge path").length,
                 });
               })()`)
              .then((s) => console.log("[canvas:probe]", s))
              .catch(() => {});
          }, 5000);
        }
        const shotAt = Number(process.env.GAMEFLOW_SHOT_DELAY_MS ?? "9000");
        if (process.env.GAMEFLOW_SHOT) {
          setTimeout(() => {
            void win?.webContents
              // 强制一次合成再抓：capturePage 有时拿到的是上一帧（实测
              // 出现"DOM 已更新但截图不变"的诡异现象）。
              .executeJavaScript("void document.body.offsetHeight")
              .then(() => win.webContents.capturePage())
              .then((img) => {
                // 先删再写：同名文件曾被复用导致"截图没变"的错觉（实测踩到）
                try { require("node:fs").unlinkSync(process.env.GAMEFLOW_SHOT); } catch {}
                require("node:fs").writeFileSync(process.env.GAMEFLOW_SHOT, img.toPNG());
                console.log("[renderer:shot]", process.env.GAMEFLOW_SHOT,
                            "bytes=", img.toPNG().length);
              })
              .catch((e) => console.error("[renderer:shot] 失败", e));
          }, shotAt);
        }
        const wantClick = process.env.GAMEFLOW_AUTOCLICK;
        const thenClick = process.env.GAMEFLOW_CLICK2;
        if (wantClick) {
          void win?.webContents
            .executeJavaScript(`(() => {
               const b = [...document.querySelectorAll("button")]
                 .find(x => x.textContent.includes(${JSON.stringify(wantClick)}));
               if (!b) return "未找到按钮";
               b.click();
               return "已点击";
             })()`)
            .then((r) => console.log("[autoclick]", r))
            .catch((e) => console.error("[autoclick] 失败", e));
          if (thenClick) {
            setTimeout(() => {
              void win?.webContents
                .executeJavaScript(`(() => {
                   const b = [...document.querySelectorAll("button")]
                     .find(x => x.textContent.trim().startsWith(${JSON.stringify(thenClick)}));
                   if (!b) return "未找到" + ${JSON.stringify(thenClick)};
                   b.click();
                   return "已点击2";
                 })()`)
                .then((r) => console.log("[autoclick:2]", r))
                .catch(() => {});
            }, 5000);
          }
          setTimeout(() => {
            void win?.webContents
              .executeJavaScript(`(() => {
                 const t = document.body.innerText;
                 return JSON.stringify({
                   stillHasInitBtn: t.includes("初始化项目"),
                   pendingCount: (t.match(/待开始/g) || []).length,
                   domLen: t.length,
                 });
               })()`)
              .then((s) => console.log("[autoclick:after]", s))
              .catch(() => {});
          }, 4000);
          // 再等一次（Core 初始化 + 前端两次 refresh 可能超过 4s）
          if (thenClick) {
            setTimeout(() => {
              void win?.webContents
                .executeJavaScript(`(() => {
                   const b = [...document.querySelectorAll("button")]
                     .find(x => x.textContent.trim().startsWith(${JSON.stringify(thenClick)}));
                   if (!b) return "未找到" + ${JSON.stringify(thenClick)};
                   b.click();
                   return "已点击2";
                 })()`)
                .then((r) => console.log("[autoclick:2]", r))
                .catch(() => {});
            }, 5000);
          }
          setTimeout(() => {
            void win?.webContents
              .executeJavaScript(`(() => {
                 const t = document.body.innerText;
                 const rows = document.querySelectorAll(".stagenav__item, .stage-row, [data-stage]").length;
                 return JSON.stringify({
                   stillHasInitBtn: t.includes("初始化项目"),
                   domLen: t.length,
                   rows,
                   head: t.slice(0, 120),
                 });
               })()`)
              .then((s) => console.log("[autoclick:final]", s))
              .catch(() => {});
          }, 9000);
          // 截图放在最后：必须等点击后的状态刷新完成，
          // 否则拍到的是"点击前"的画面，会让人误以为没生效。
          setTimeout(() => {
            void win?.webContents
              // 强制一次合成再抓：capturePage 有时拿到的是上一帧（实测
              // 出现"DOM 已更新但截图不变"的诡异现象）。
              .executeJavaScript("void document.body.offsetHeight")
              .then(() => win.webContents.capturePage())
              .then((img) => {
                const out = process.env.GAMEFLOW_SHOT;
                if (out) {
                  require("node:fs").writeFileSync(out, img.toPNG());
                  console.log("[renderer:shot]", out);
                }
              })
              .catch(() => {});
          }, 10000);
        }
      }, 2500);
    });
  }
  app.on("activate", () => {
    if (BrowserWindow.getAllWindows().length === 0) createWindow();
  });
});

app.on("window-all-closed", () => {
  app.quit();
});
