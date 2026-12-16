# GameFlow

以工作流为核心的游戏开发流水线工作室。设计见 [`docs/`](docs/00-总纲.md)（v1.4）。

**当前处于实施阶段 M0**（地基）。设计与实现的一致性以 `docs/` 为准。

---

## 当前进度

| 能力 | 状态 | 位置 |
|---|---|---|
| ACP 客户端（传输 / 协议 v1 映射 / 连接 / 会话 / 取消 / 权限） | ✅ M0 | [`internal/acpclient`](internal/acpclient/export.go) |
| 可脚本化 mock ACP agent（脚本、能力位、故障注入） | ✅ M0 | [`cmd/mock-acp-agent`](cmd/mock-acp-agent/main.go) |
| 端到端测试（握手 / 流式 / 取消 / 权限 / 故障 / 崩溃） | ✅ M0 | [`internal/acpclient/e2e_test.go`](internal/acpclient/e2e_test.go) |
| 架构守护（SDK 不得泄漏到 `internal/acpclient` 之外） | ✅ M0 | [`internal/acpclient/arch_test.go`](internal/acpclient/arch_test.go) |
| Project Store（原子写 / 修订号 / requestId 幂等 / fsnotify 监听） | ✅ M0 | [`internal/projectstore`](internal/projectstore/store.go) |
| Core 进程 + stdio NDJSON 契约（hello / command / state / event） | ✅ M0 | [`cmd/gameflow-core`](cmd/gameflow-core/main.go)、[`internal/ipc`](internal/ipc/codec.go) |
| React 19 + TS 前端（连接面板 / 能力矩阵 / 桥接层） | ✅ M0 | [`frontend/`](frontend/src/App.tsx) |
| **阶段状态机**（7 状态 / 3 标记 / 19 条转移 / canSign 五条件） | ✅ M1 | [`internal/workflow`](internal/workflow/machine.go) |
| 阶段命令与落盘（`stage/create` · `stage/apply` · `stage/get`） | ✅ M1 | [`cmd/gameflow-core`](cmd/gameflow-core/main.go) |
| **门禁求值**（检查注册表 / L0–L1 / 逐层短路 / GateReport 落盘） | ✅ M1 | [`internal/gate`](internal/gate/report.go) |
| **审查闭环**（结构化 ReviewReport / 引擎判定 verdict / 轮次编排） | ✅ M1 | [`internal/review`](internal/review/review.go) |
| **签署账本**（append-only / 撤销原因受控 / 有效签署回放） | ✅ M1 | [`internal/signoff`](internal/signoff/ledger.go) |
| **影响分析**（内容寻址基线 / 依赖闭包 / T16·T17 撤销 / 受影响检查项） | ✅ M1 | [`internal/impact`](internal/impact/analyze.go) |
| **前端 M1**：阶段导航 / 证据卡 / 运行门禁 / 签署 | ✅ M1 | [`frontend/src/ui`](frontend/src/ui/StageNav.tsx) |
| **对话流**：Core 会话命令 + 流式事件 + 权限卡 + 立即打断 | ✅ M1 | [`cmd/gameflow-core/session.go`](cmd/gameflow-core/session.go)、[`ConversationView.tsx`](frontend/src/ui/ConversationView.tsx) |
| **MCP 工具服务器**（agent 读状态/自检门禁/提交审查） | ✅ M1 | [`internal/mcpserver`](internal/mcpserver/server.go)、[`cmd/gameflow-tools`](cmd/gameflow-tools/main.go) |
| **项目初始化**（gameflow.yaml + 十阶段文档，幂等） | ✅ M1 | [`internal/project`](internal/project/project.go) |
| **自动编排**（回合结束 → AGENT_END → 门禁 → EVALUATE） | ✅ M1 | [`cmd/gameflow-core/session.go`](cmd/gameflow-core/session.go) |
| **审查编排**（独立 reviewer 会话 + 审查契约 + MCP 提交） | ✅ M2 | [`cmd/gameflow-core/review_request.go`](cmd/gameflow-core/review_request.go) |
| **真实 agent 接入**（Claude Code 经官方 ACP 适配器，MCP 自检闭环） | ✅ M2 已实测 | [`cmd/agent-probe`](cmd/agent-probe/main.go)、[`scripts/real-agent-smoke.sh`](scripts/real-agent-smoke.sh) |
| **审查意见回灌**（`revise/request`：T13/T2 + 结构化意见） | ✅ M2 已实测 | [`cmd/gameflow-core/review_request.go`](cmd/gameflow-core/review_request.go) |
| **审查失败自动返工**（T10 自动回灌 / T11 升级人工） | ✅ M2 | [`cmd/gameflow-core/main.go`](cmd/gameflow-core/main.go) |
| **并行阶段 + 依赖门禁**（按阶段分锁 / 硬依赖强制） | ✅ M2 | [`cmd/gameflow-core/parallel.go`](cmd/gameflow-core/parallel.go) |
| **真实并行实测**（两个 Claude 会话同时跑阶段 4 与 6） | ✅ M2 已实测 | [`scripts/real-parallel-smoke.sh`](scripts/real-parallel-smoke.sh) |
| **并行可见性**（并行提示条 / 未读角标 / 多阶段运行指示） | ✅ M2 | [`ParallelBanner.tsx`](frontend/src/ui/ParallelBanner.tsx) |
| **用量与成本追踪**（token / 费用按阶段汇总，N6） | ✅ M2 已实测 | [`UsagePanel.tsx`](frontend/src/ui/UsagePanel.tsx) |
| **agent 请求签署**（`gameflow_signoff_request`，不推进状态） | ✅ M2 | [`signoff/request.go`](internal/signoff/request.go) |
| **L2 视觉验收**（拼图 / 视觉评审会话 / 评分卡 / 门禁消费） | ✅ M3 已实测 | [`internal/vision`](internal/vision/sheet.go)、[`vision_request.go`](cmd/gameflow-core/vision_request.go) |
| **帧动画查看器**（胶片条 / 洋葱皮 / QC 条 / 缩放） | ✅ M3 | [`FrameInspector.tsx`](frontend/src/ui/FrameInspector.tsx) |
| **画布子系统**（语义/布局分离 / ULID / 陈旧传播 / 引用校验） | ✅ M3 | [`internal/canvas`](internal/canvas/canvas.go)、[`CanvasView.tsx`](frontend/src/ui/CanvasView.tsx) |
| **导演台**（多轨时间线 / start-end 契约 / 吸附 / 预演采样） | ✅ M3 | [`internal/director`](internal/director/timeline.go)、[`DirectorView.tsx`](frontend/src/ui/DirectorView.tsx) |
| **EngineAdapter**（Phaser 4.2.1 / melonJS 20.18.0，构建真实通过） | ✅ M4 已实测 | [`internal/engine`](internal/engine/engine.go) |
| **确定性回放**（三路线剧本 + 逐帧哈希 + 阶段 9 门禁） | ✅ M4 已实测 | [`engine/replay_contract.go`](internal/engine/replay_contract.go) |
| **十阶段全链路**（10/10 门禁通过 + 审查 + 签署 + 账本） | ✅ M2–M4 收口 | [`scripts/e2e-full-pipeline.sh`](scripts/e2e-full-pipeline.sh) |
| Wails 桌面壳 | 🚫 环境受阻 | 本机缺少 `gtk+-3.0` / `webkit2gtk` 开发库且无 sudo，`wails build` 无法运行 |

## 架构现状（M0）

```
┌──────────────────────────────┐
│ React 19 UI（frontend/）      │  jsdom 下可测；不直接碰协议字节
│  ConnectionPanel / CoreClient │
└──────────────┬───────────────┘
               │ window.__GAMEFLOW_BRIDGE__（唯一与 Wails 耦合的契约）
┌──────────────▼───────────────┐
│ Wails Go 壳                   │  ⬜ 未实现：需系统 WebView 开发库
└──────────────┬───────────────┘
               │ stdio NDJSON（internal/ipc）
┌──────────────▼───────────────┐
│ gameflow-core（独立进程）      │  ✅ 可无头运行、可 CI
│  ├ Project Store              │
│  └ internal/acpclient         │
└──────────────┬───────────────┘
               │ stdio NDJSON（ACP v1）
        ┌──────▼──────┐
        │ ACP agent    │  第三方 CLI / mock-acp-agent
        └─────────────┘
```

**唯一缺口是 Wails 壳**：它只做"窗口 + 启动 Core + 把 NDJSON 行转发给
`window.__GAMEFLOW_BRIDGE__`"，不含任何领域逻辑。契约已在
[`frontend/src/bridge/wails.ts`](frontend/src/bridge/wails.ts) 固定，
装好 `libwebkit2gtk-4.1-dev` / `libgtk-3-dev` 后即可补上。

## 环境要求

- **Go 1.26+**（本机已装在 `~/.local/opt/go1.26`，`~/.local/bin/go` 已软链）
- 前端：Node 22 + pnpm 9（已通过 corepack 激活，`~/.local/bin/pnpm`）
- 桌面壳（后续）：Wails 3.1 CLI + `libgtk-3-dev` / `libwebkit2gtk-4.1-dev`

## 常用命令

```bash
# 全量测试（含竞态检测）
go test -race ./...

# 构建全部
go build ./...

# 按文档规格启动 mock agent（默认场景）
go run ./cmd/mock-acp-agent

# 指定场景
go run ./cmd/mock-acp-agent --script cmd/mock-acp-agent/testdata/scenario.example.json

# 无头运行 Core（stdin 喂 NDJSON）
echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}' | go run ./cmd/gameflow-core --project .

# 前端：测试与构建
cd frontend && pnpm test && pnpm build
```

## 阶段状态机（M1）

[`internal/workflow`](internal/workflow/machine.go) 是"能不能往下走"的唯一判定处：

- 7 状态：`idle → running → gatable → reviewing → signable → signed`，另有 `halted`
- 3 叠加标记：`stale` / `paused` / `needsHuman`
- 19 条转移（T1–T19），**穷举且互斥**；未列出的组合一律拒绝并写 `stage.transition.rejected`
- **`signed` 只能由 T12 产生**，守卫是 `canSign` 五条件：门禁 `pass`（或 `not_applicable` + 显式确认）、审查 `pass`、`stale=false`、警告逐条确认、有签署权限
- 每次成功转移写一条 `stage.transition`（载荷含 `transition: Tn`），副作用事件单独列出

```go
st := workflow.NewStage(4, "数值设计")
res := workflow.Apply(st, workflow.EvStart, workflow.Input{})
// res.Applied == true, res.Transition == "T1", st.Status == running
```

磁盘集成（同一套原子写/幂等/修订号）：

```go
res, saved, err := workflow.ApplyAndSave(ctx, store, 4, workflow.EvStart, in, "req-1")
```

Core 通过 IPC 暴露同一能力：

| 命令 | 参数 | 返回 |
|---|---|---|
| `stage/create` | `stageId`(1–10)、`name` | `{stage}` |
| `stage/apply` | `stageId`、`event`、守卫事实（`gate`/`review`/`stopReason`/…） | `{result, stage}` |
| `stage/get` | `stageId` | `{stage}` |

## 门禁求值（M1）

[`internal/gate`](internal/gate/report.go) 把"机器证据"变成可复核的报告：

- **四层模型**：L0 存在性/格式 → L1 确定性校验 → L2 视觉验收（M1 无）→ L3 人工签署
- **逐层短路**：L0 有 blocking 失败 → L1/L2 记 `skipped`（不是 pass）
- **独立聚合**：warning 的失败只进 `warnings`，不覆盖同层 blocking 的失败
- **语义区分**（重要）：
  - 文件缺失 / 内容不合规 → `fail`（产出问题）
  - 检查类型未实现 / 视觉评审未配置 / 路径越界 → `error`（无法检查，阻塞，绝不当通过）
  - 本阶段无该层检查项 → 层 `not_applicable`（模板事实）
  - 零检查项且模板未声明 `gateMode: none` → `error`（G12）
- **确定性**：L0/L1 不读时钟与环境，同一磁盘内容重跑结果完全一致（测试用固定 `Now` 断言两次序列化相同）
- 报告落盘：`gameflow/gates/<stage>/<gateRev>.json`，`dependsOnFiles` 供影响分析反查

```go
reg := gate.DefaultRegistry()
rep := gate.Evaluate(ctx, projectRoot, 1, reg.For(1), gate.Options{Now: time.Now()})
// rep.Overall == "pass" | "fail" | "error" | "not_applicable"
```

**十阶段清单已全覆盖**（对齐 docs/03 §3.3）：每个阶段都有 L0（存在性/格式）与 L1（确定性）检查项，
不再有阶段因"零检查项"被 G12 判 error。

| 阶段 | L0 | L1 |
|---|---|---|
| 1 立项 | pitch 存在 / ≥200 字 / 文档 ≥3 份 | 竞品 ≥300 字；范围 ≤1 页（warning） |
| 2 剧情 | lore 存在；术语表可解析 | 术语唯一；势力 3–5 |
| 3 玩法 | GDD 存在 | 设计支柱恰 3 条；核心循环三层 |
| 4 数值 | 5 张 CSV 可解析 | 属性唯一；成长单调；经济比值 0.8–1.2 |
| 5 关卡 | 文档 + 2 张曲线 CSV | 难度单调；节奏无连续 3 段同值 |
| 6 人物 | 2 个 md 存在 | 角色编号唯一；空话检测（warning） |
| 7 素材 | 素材目录非空；配方库字段 | 命名规范 |
| 8 抽帧 | 帧目录；动画配置；QC 报告 | QC 阈值：purity ≥0.9 / loop ≤0.10 / drift ≤2px |
| 9 骨架 | 工程文件 + 源码入口 | 引擎依赖版本锁定（禁用 floating） |
| 10 验收 | 验收报告存在 | **上游 9 阶段全部 signed**；十维逐条结论 |

**L2（视觉验收）默认不进入清单**：视觉评审会话属 M3，当前没有实现。若打开
`Registry.WithVision()`，阶段 5–10 会出现 L2 检查项，此时 `Options.HasL2` 必须为真，
否则按 G8 返回 `error`——绝不静默跳过（"不适用"与"不可用"严格区分）。

Core 命令：

| 命令 | 参数 | 返回 |
|---|---|---|
| `gate/run` | `stageId` | `{report, gateRevision, path}` + `gate.reported` 事件 |
| `gate/get` | `stageId` | `{report}`（最新一份） |

## 审查闭环与签署账本（M1）

**审查**（[`internal/review`](internal/review/review.go)）：`verdict` 由引擎计算，**不信任 agent 自报**：

- `fail` ⇔ 存在 P0 issue **或** 任一维度 score ≤ 1；否则 `pass`，P1/P2 进 `warnings`
- agent 自报 verdict 与引擎判定不一致 → 直接拒绝（协议违规），不落盘
- 轮次由引擎决定（阶段已完成轮次 + 1），不接受自报
- 复审（`rereview`）可翻案，最终 verdict 取复审结论
- 落盘：`gameflow/reviews/<stage>/r<round>.json`

**签署**（[`internal/signoff`](internal/signoff/ledger.go)）：append-only 账本 `gameflow/signoffs/<stage>.jsonl`

| 记录 | 必填 |
|---|---|
| `signed` | `by`、`gateRevision`、`baselineHash` |
| `revoked` | `reason` ∈ {`upstream_changed`(+`upstream`), `integrity_check_failed`(+`detail`)} |
| `reopened` | `by` |
| `reconfirmed` | `by`、`gateRevision` |

"当前是否有有效签署"由按序回放推导（`signed`→有效，`revoked`/`reopened`→无效，`reconfirmed`→保持有效），历史绝不改写。

**签署前置条件**（与状态机 canSign 一致）：`signable` 状态、门禁 pass、审查 pass、非 stale、**审查警告逐条确认**、有签署权限；签署绑定 `baselineHash`（对 `context/` 内容做 sha256 内容寻址）。

Core 命令：

| 命令 | 参数 | 行为 |
|---|---|---|
| `review/submit` | `stageId`、`report` | 校验并落盘报告 → 驱动 T9/T10/T11 |
| `signoff/sign` | `stageId`、`acknowledgedWarnings`、`comment` | 校验警告已确认 → T12 → 写账本 |
| `signoff/get` | `stageId` | 返回账本记录与当前有效签署 |

## 真实 agent 实测（M2）

**已在真实 Claude Code 上跑通**，不是只有 mock：

```
claude 2.1.293 (Claude Code)  ← 本机已装
npx -y @agentclientprotocol/claude-agent-acp@0.114.0  ← 官方适配器
```

探测结果（`cmd/agent-probe`）：

```
已连接: @agentclientprotocol/claude-agent-acp 0.114.0
能力: image=true resume=true load=true close=true mcpHttp=true configOptions=true
```

**闭环实测**（`scripts/real-agent-smoke.sh`）：

1. `project/init` 建项目 → `agent/connect` 起 Claude Code → `session/open`
2. 一条 prompt 让 agent「用 MCP 读检查要求 → 补齐产出 → 自检门禁」
3. agent 通过 `gameflow_stage_get` 看到「立项文档 ≥3 份」等要求，
   自己补出 4 份文档（pitch 3237B、竞品 6445B、范围 2432B、类型决策 4345B）
4. agent 调 `gameflow_gate_run` 自检**两次**（磁盘上留下 `gates/1/1.json`、`2.json`，均 pass）
5. 回合结束 → Core 自动跑门禁 → `overall=pass` → 自动 T7 → `reviewing`

这次实测还验证了一个关键性质：**第一次让它随手写产出时，我们判了 fail**
（只交 2 份文档，要求 3 份）——机器没有被 agent 的"完成"话术骗过。
这正是 docs/01 §5.1 说的"门禁是证据的函数，不是状态标志"。

```bash
go run ./cmd/agent-probe --agent "npx -y @agentclientprotocol/claude-agent-acp@0.114.0"
./scripts/real-agent-smoke.sh /tmp/gf-real
```

## 审查编排（M2）

`review/request` 把「审查者独立于产出者」落成具体流程（docs/03 §4）：

1. 只有阶段处于 `reviewing` 才允许发起，否则明确报错（不静默）；
2. 会话按 **`阶段 + 角色`** 索引——`producer` 与 `reviewer` 是两个独立 ACP session，
   可以绑定不同 agent（交叉审查）；
3. 审查回合注入**审查契约**提示词：先 `gameflow_stage_get` 读检查要求、
   `gameflow_artifact_read` 读产出摘要、`gameflow_gate_run` 复核机器证据，
   最后**必须**调 `gameflow_review_submit` 提交结构化报告；
4. 提交动作本身驱动 T9/T10/T11；**agent 只写自由文本不会被识别**（G7：不能自证）；
5. 只有当审查者真的提交了报告，阶段才会离开 `reviewing`——否则如实回 `stillWaiting`。

前端：`reviewing` 状态的证据卡出现「发起审查」按钮。

**真实审查者实测**（Claude Code 0.114.0）：它按契约依次调用了
`gameflow_stage_get` → `gameflow_artifact_read` → `gameflow_gate_run` → `gameflow_review_submit`，
产出的报告是**结构化数据**（4 个维度、4×P1 + 5×P2、可读的 summary），
并且指出了真实内容缺陷（如"单局时长在不同文档间自相矛盾"、"4 条设计支柱与阶段 3 门禁要求恰好 3 条冲突"）。
报告落盘在 `gameflow/reviews/1/r1.json`，阶段推进到 `signable`。

### 无人值守的权限策略（实测踩坑后加的）

真实审查第一次**失败**了：审查者调 `gameflow_review_submit` 时触发了权限请求，
但无头运行没有 UI 回应，10 分钟后按默认拒绝 → 报告没落盘、阶段却已推进到 signable。

因此新增 `--permission-policy`（默认仍是最安全的 `ask`）：

| 策略 | 行为 | 用途 |
|---|---|---|
| `ask`（默认） | 发事件给 UI 等裁决；无人回应/超时 → **拒绝** | 交互式使用 |
| `allow_readonly` | 只读工具（read/search/fetch/think）自动允许 | 只读巡检、无人值守调研 |
| `allow_contract` | 只读 + `gameflow_*` 契约工具（写操作经 Project Store） | **无人值守跑通产出→审查→签署，推荐** |
| `allow_all` | 全部自动允许 | 仅受控自动化测试，会打警告 |

自动裁决会发 `agent.permission.auto` 事件（带 `policy` 与 `allowed`），**放宽不是隐身操作**。

## 并行阶段与依赖门禁（M2）

两件事一起做才有意义：**能并行** + **不该并行的别放行**。

**1. 按阶段分锁（不再全局串行）**

早期所有阶段操作共用一把 `stageMu`，导致文档要求的并行组 `{4,6}`、`{7,8,9}`
根本并不起来。正确的不变式是"**同一阶段**单写者"，不是"整个项目单写者"：

```go
stageLocks.Lock(stageID)   // 阶段 A 与阶段 B 互不阻塞
```

跨阶段的原子性由 Project Store 的每文档写锁保证，不需要全局锁。

**2. 硬依赖门岗（编排器强制）**

依赖图与 [docs/03 §1.1](docs/03-工作流引擎设计.md) 一致（有守护测试逐条核对）：

```
1→2→3；3→4、3→6；4→5；6→7→8；5+8→9；9→10
```

启动类事件（T1/T2）会先校验**所有硬依赖已 signed**，不满足直接拒绝并列出缺哪个阶段：

```
阶段 5 的硬依赖尚未签署: [4]（先完成这些阶段）
```

UI 的锁只是提示，**真正的拦截在编排器**——这一点在修一个既有测试时被验证了：
那个测试直接启动阶段 4（依赖 3 未签署），当场被门岗拦下。

## 人工视觉兜底 + 门禁推进缺陷（本轮）

**两个真实缺口**：

### 1. L2 只能靠 agent 提交评分卡 → agent 不可用时流水线永久卡住

修复：新增 `vision/submit` 命令与 `VisionFallback` UI（评分档位、P0 标记、引擎判定预览）。
边界清楚——**这不是给 agent 开后门**：

- 只接受该阶段**声明过**的 checkId（防伪造检查项）
- 依赖门岗照常生效
- 评分规则仍由引擎计算，自报不一致会被拒
- 落盘记录 `submittedBy`（`human:...` / `agent`），可审计

实测：`/tmp/gf-run2b` 阶段 6 卡在 "L2 缺评分卡 → error"，人工提交后门禁立即 `L2: pass`。

### 2. `gate/run` 不推进状态机 → 门禁 pass 但阶段永远停在 gatable

表现为"门禁明明通过了，阶段就是不动"。根因有两层：

1. `gateRun` 只求值落盘，不触发 `EVALUATE`；
2. 补上推进后仍失败——内部 `EVALUATE` **复用了 `gate/run` 的 requestId**，
   触发幂等冲突 `conflict:request_id`，被静默吞掉。

修复：gatable 阶段门禁求值后自动推进，且内部事件用派生 id（`<rid>:evaluate`）。
回归守卫 `TestCoreGateRunAdvancesGatableStage` 断言"带 requestId 的 gate/run 必须推进到 reviewing"。

**这两个缺陷的共同特征**：状态看起来"就差一步"，但那一步永远走不到。
排查时把中间结果（`advanced` 字段）显式返回，才看到 `conflict:request_id`——
**静默吞掉错误是这类问题的最大帮凶**。

## 视觉评审路径的三个缺陷（上轮修复）

真实跑阶段 6 的 L2 剪影验收时，连续四类失败逐一排查：

| 现象 | 根因 | 修复 |
|---|---|---|
| `vision/request` 返回后 agent 零输出、零工具调用 | **同步 `Prompt` 阻塞命令队列**（命令 FIFO），agent 的回调全被饿死 | 改为异步 `go func` + `recordUsage`，与 `session/prompt` 一致 |
| 视觉验收能绕过上游依赖 | `visionRequest` 没走依赖门岗 | 加 `requireDeps`，并补回归测试 |
| 视觉提示词"跑偏" | 提示词写死了阶段 8 的帧动画场景（"先生成拼图"），阶段 5/6 的证据其实是单张图 | 改为**按检查项**给出证据路径与判断要点（`visionFocus`） |
| 视觉会话仍不工作 | 本机 `~/.claude/settings.json` 在会话中途被改成无效模型 `MiniMax-M3.1-Flash-Preview[1m]`，`claude -p` 直接报 `unrecognized_model` | **外部环境问题**，非代码缺陷；记录于此避免误判 |

第 4 条尤其重要：当时所有 phase 6 会话都 `turn: error`，看起来像我的会话编排坏了。
直到直接跑 `claude -p "say ok"` 才确认是**外部模型配置被改**。
教训：**怀疑自己代码之前，先用最小命令验证依赖的环境是否还健康**。

顺带修掉两个执行环境问题：`/tmp` 被多个 160MB 的 e2e 项目撑满导致
`go test -race` 报 `no space left on device`（表现像编译失败/测试失败，实为磁盘满）。

## SVG → PNG 证据渲染（补 L2 产出能力）

**问题**：6 个 L2 检查都要 PNG 证据（流程图 / 剪影图 / 拼图 / 场景截图 / Demo 拼图），
但 agent 环境常常没有绘图库（实测本机无 matplotlib / PIL）。

**方案**：SVG 是**纯文本**，agent 能直接写；Core 用 Go 标准库栅格化成 PNG。
新 MCP 工具 `gameflow_vision_render_svg(stage, name, svg)`，零外部图形依赖。

支持图元：`rect` / `circle` / `ellipse` / `line` / `polyline` / `polygon` / `text` / `g`（transform），
样式支持 fill / stroke / stroke-width / opacity / font-size / text-anchor。
**不支持的图元会被明确报告**，不静默画出残缺图。

### 这里发生了一次"自我打脸"，值得完整记录

第一版为了不引入字体依赖，把 `<text>` 画成**实心色块占位**。真实 Claude 视觉评审随即判 fail：

> **P0** 所有文字均为纯色实心矩形占位块，不含任何字形。直接解码 PNG 像素确认：
> 全图仅 12 种颜色、无任何抗锯齿过渡像素……文字根本没有被渲染成字形
> **评分**：`text_legibility: 0`（其余维度 2–3）

**这个判定是对的**——看不懂文字的图不能当视觉验收证据。

修复：接入 `golang.org/x/image/font` + 系统 CJK 字体（NotoSansCJK，TTC 集合），
真正渲染字形。修复后同一个视觉评审者给出的对比：

| | 修复前 | 修复后 |
|---|---|---|
| PNG 大小 | 4,656 B | 167,780 B（36×，抗锯齿像素） |
| `text_legibility` | **0** | **3** |
| verdict | fail | **pass** |

这轮最有说服力的地方在于：**缺陷不是我发现的，是视觉验收系统抓出来的**——
系统按设计工作，并且驱动了一次真实的实现改进。

回归守卫 [`TestTextRendersRealGlyphs`](internal/vision/svg_test.go)：
用灰度层次数量判断"是真字形还是色块"（真字形抗锯齿会产生 8+ 级灰度，色块只有 2–3 级）。

## 真实数据期跑通（阶段 4）

真实 Claude Code 跑阶段 4（数值设计），门禁 pass，产出 6 个文件：

```
04_属性表.csv / 04_实体表.csv / 04_公式表.csv / 04_成长曲线.csv / 04_掉落经济表.csv
04_数值设计说明.md
```

**门禁与审查的分工在这里体现得很清楚**：

- 门禁（L1）判"确定性属性"：CSV 可解析、属性 ID 唯一、经验曲线单调递增、
  经济总产出/总消耗比在 0.7–1.3 → **全部 pass**
- 审查（L2 语义）判"设计合理性"：抓到 4 个 P1 实质问题
  - 公式引用了属性表中**不存在**的量（敌人基础移速、敌人半径）
  - 强化条目解锁数量自相矛盾（2+2+1=5 vs 声称 6 条全部可达）
  - 狂躁映射漏掉 GDD 要求的「裂变更多」，与已签署 GDD 冲突
  - 散射/穿透未接入任何公式

**只看门禁 pass 就签，会签下一份有 4 个 P1 缺陷的数值表**。两层缺一不可。

## 门禁确定性缺陷（重要修复）

**问题**：L2（视觉验收）是否进入检查清单，早期用的是"当前有没有连支持图像的 agent"。

**后果**：同一份产出，连了 agent 时门禁判 `error`（缺评分卡），没连时判 `not_applicable`（不适用）。
**门禁结论随运行期状态漂移**——签署因此失去可比性与可复现性。

**修复**：L2 开关改为**项目配置** `project.vision.enabled`（缺省启用，向后兼容旧配置），
并且 core **不再缓存**配置（`project/init` 可能在 core 启动后才落盘，缓存会让配置静默失效）。

回归守卫 [`TestL2ActivationIsStableAcrossAgentState`](cmd/gameflow-core/main_test.go)：
连图像 agent / 连非图像 agent / 不连任何 agent，三种状态下 L2 结论必须完全一致。

## 真实十阶段连续跑通（M2 强化验证）

真实 Claude Code 连续跑通阶段 1–3（非脚本 fixture）：

| 阶段 | 结果 | 用量 |
|---|---|---|
| 1 立项 | gate pass → 审查 pass → **signed** | in 24447 / out 4329 |
| 2 世界观 | gate pass → 审查 pass（12 警告/9 问题）→ **signed** | in 28025 / out 3832 |
| 3 GDD | gate pass → 审查 **fail** → 自动返工 | in 52262 / out 19687 |

**阶段 3 的 fail 是这次验证最有价值的部分**——审查者抓到了真实的设计矛盾：

> **P0** 分钟级循环时长算术不可能：4 个房间 × 60–90 秒 = 4–6 分钟，
> 与"单局 15–20 分钟"直接冲突且未列入待定问题
> **P0** 支柱二 B3"不存在安全区捡回响的路径"被本文自己设计的"清场后捡完晶体"路径推翻
> **P1** 3 选 1 强化面板的触发次数在三处不一致（4 次 / 3 次 / 称"Boss 房前不再触发"）

这是**真实的审查质量**，不是走过场。系统随即按 T10 自动返工。

**同时发现并修复了一个编排缺口**：返工后门禁通过、阶段回到 `reviewing`，
但**没有人触发新一轮审查**——闭环断在半路，阶段一直挂着 fail 的旧结论。
现在 `advanceAfterTurn` 在进入 reviewing 且此前审查为 fail 时会**自动发起复审**
（`review.auto` 事件），并把触发放在解锁之后（否则自死锁）。

## 签署完整性（三轮修复）

签署是最需要"不可绕过"的地方。三轮实测暴露出三个**表面状态正确、实际数据缺失**的缺陷：

| 缺陷 | 现象 | 修复 |
|---|---|---|
| `stage/apply SIGN` 不写账本 | 阶段 signed 但 `signoffs/` 目录不存在 | 所有签署入口统一走 `finalizeSignoff` |
| T12 不写 `signedAt` | 账本有记录，阶段文档 `signedAt` 为空 | 状态机在 T12 内写入（唯一权威来源） |
| `stage/apply SIGN` 不带基线 | `baselineHash` 为空 → 影响分析无基准 | 签署前计算 baseline，两条路径等价 |

共同特征：**表面完全正确**（10/10 signed、gate=pass），只有去查账本/基线文件才会发现。
现在有 3 组回归测试逐字段断言：账本存在且是 `signed`、带 `gateRevision` 与 `baselineHash`、
阶段文档 `signedAt` 非空且是 RFC3339、content-addressed 基线目录已创建。

## 十阶段全链路（M2–M4 收口）

端到端跑通整条流水线：`project/init` → 每阶段 `门禁 → 审查(pass) → 签署` → 十阶段全 signed。

```
阶段  1 立项与类型选择      signed  gate=pass
阶段  2 剧情与世界观       signed  gate=pass
阶段  3 玩法设计         signed  gate=pass
阶段  4 数值设计         signed  gate=pass
阶段  5 关卡设计         signed  gate=pass
阶段  6 人物设计         signed  gate=pass
阶段  7 AI 素材生成      signed  gate=pass
阶段  8 精灵图与视频抽帧     signed  gate=pass
阶段  9 游戏骨架搭建       signed  gate=pass
阶段 10 Demo 集成验收    signed  gate=pass
已签署阶段: 10/10    签署账本文件: 10 个
```

```bash
./scripts/e2e-full-pipeline.sh /tmp/gf-e2e
```

**这轮逮到一个严重的完整性漏洞**：

`stage/apply SIGN` 能推进状态机到 `signed`，但**只调了 signoff/sign 才写账本**。
结果：阶段显示 signed，而 `gameflow/signoffs/` 目录根本不存在，
`signedAt` 与 `baselineHash` 都是**空字符串**——意味着
**签署历史不可审计、影响分析没有基线**。

这类漏洞最危险的地方在于：**表面状态完全正确**（10/10 signed、每阶段 gate=pass），
只有去查账本文件才会发现。修复方式：

```
所有签署入口 → finalizeSignoff()
  ├─ 缺 baselineHash 就补算并回写阶段文档（signedAt 也不能留空）
  ├─ 写 append-only 账本（type=signed + gateRevision + baselineHash）
  └─ 存 content-addressed 基线（影响分析依赖它）
```

修复过程中还踩到一次**自死锁**：`finalizeSignoff` 在已持有阶段分锁的调用路径里
又去取同一把锁，表现为"等待响应超时"。已改为不在内部重新加锁。

回归守卫：[`TestCoreStageApplySignWritesLedger`](cmd/gameflow-core/main_test.go) 逐条断言
账本存在、记录是 signed、带 gateRevision 与 baselineHash、阶段文档字段非空、基线目录已创建。

## 确定性回放（M4）

让机器"试玩"的核心（docs/03 §6.1–6.2）。游戏侧暴露 Determinism Bridge，
Core 用三路线剧本驱动并判定——**不靠像素比对，靠状态哈希与事件流**。

**三路线（docs/03 §6.2 的硬要求）**，真实数据：

| 路线 | 剧本 | 真实结果 |
|---|---|---|
| `expert` | 按住右走到底 | 100 帧通关，hpRatio **1.00**，damage **0** |
| `novice` | 走走停停 | 140 帧通关，hpRatio **0.72**，damage **28** |
| `idle` | 挂机 | 150 帧死亡，hpRatio **0.00** |

**确定性证明**：同一剧本跑两次，逐帧 `stateHash` 完全一致（`runHash` 相同）。

**阶段 9 门禁真实通过**：

```
engine.replay.three_routes: pass | 三路线通过，expert 共 100 帧且回放确定
```

**三个实测踩到的坑**（都是"看起来通、其实没通"的类型）：

1. **npm 横幅污染 stdout**：`npm run replay` 会先打印 `> replay / > node ...`，
   破坏"stdout 是纯 JSON"契约 → 用 `--silent` + 兜底截取 JSON。
2. **从最后一个 `{` 截取 JSON 会截错**：回放结果里含 `trajectory:[{...}]`，
   从末尾找 `{` 拿到的是轨迹片段，解析"成功"但字段全空。改为从**第一个** `{` 开始扫描配对。
3. **输出截断让 JSON 静默失效**：逐帧哈希很容易超过 8000 字符，通用执行器的截断
   把 JSON 切断了。回放改用 `runCommandFull`（不截断）。

这三个问题都会表现为"回放成功但数据为空"，如果不逐层核对很容易误判。

**逻辑与渲染解耦**：模板自带 `src/logic.ts`（纯逻辑，无 Phaser/DOM/Math.random），
`scripts/replay.ts` 在 Node 里直接驱动它——所以回放不需要浏览器，也就天然确定。

**按键语义**：注入的键保持"按住"直到显式释放（`-right`），这是真实键盘语义；
只处理单帧输入的实现会让"按住右"走不动（我第一版就是这样，三路线结果完全相同）。

## EngineAdapter（M4）

引擎差异隔离层（docs/02 §4.4）。**工作流、门禁、签署不 import 任何引擎 SDK**，
只依赖统一接口与统一结果形状，因此门禁的 L1 逻辑只写一套。

**四个引擎的真实状态**：

| 引擎 | Support | 脚手架 | 构建 | dev server | 回放 |
|---|---|---|---|---|---|
| Phaser 4.2.1 | `priority` | ✅ | ✅ **真实通过** | ✅ | ✅（需工程提供 replay 脚本） |
| melonJS 20.18.0 | `priority` | ✅ | ✅ 同构 | ✅ | ✅ |
| Godot 4 | `deferred` | ✗ 返回 `ErrDeferred` | ✗ | ✗ | ✗ |
| Flame | `deferred` | ✗ 返回 `ErrDeferred` | ✗ | ✗ | ✗ |

**"暂缓"绝不假装成功**：deferred 适配器的每个方法都返回 `ErrDeferred`，
有专门测试 `TestDeferredEnginesNeverPretendSuccess` 逐方法断言。

**真实实测**（不是 mock）：

```
engine/scaffold phaser 4.2.1 → 生成 game/{package.json,index.html,src/main.ts,tsconfig.json}
  package.json: {"phaser":"4.2.1"}（精确版本，无 ^ ~）
pnpm install → 真实安装 Phaser
engine/build phaser → ok=true, exit=0, 3454ms, dist/ 产出
engine/build godot  → ErrDeferred（正确拒绝）
```

**"可替换"的证明**：两个优先引擎跑同一套契约测试（`TestContractParityBetweenEngines`）——
能力矩阵一致、`ProjectFiles` 一致、脚手架产出三件套一致、诊断口径一致。
两个模板注入**完全相同**的确定性回放桥（`__GAMEFLOW_BRIDGE__` + `stateHash` + 固定 tick），
这就是"换引擎不改工作流"的具体含义。

**安全语义**：脚手架**不覆盖已有文件**（`writeIfAbsent`）——agent 写的游戏代码不会被模板冲掉，
跳过时给 `warning` 而不是静默。

## 导演台（M3）

镜头时间线编排与预演（docs/04 §2）。

**核心契约修正**（旧原型最典型的缺陷）：时长统一用 **`start`/`end`（秒）**，
**没有 `duration` 字段**。旧原型时间线项用 `item.get("duration")` 而客户端写的是
`start/end`，导致预演时长恒为 1 秒。这里在 Go struct 与 TS interface 两层都**从类型上排除**
独立 duration 字段，`Clip.Duration()` / `clipDuration()` 永远由 `end - start` 推导。

另外两条：
- **fps 是时间线级**；片段的动画 fps 在 `props.fps`（不混用）
- **同一轨道片段不可重叠**（首尾相接允许），校验会明确指出哪两个片段重叠

**Go 侧**（[internal/director](internal/director/timeline.go)，16 个测试）：

| 能力 | 说明 |
|---|---|
| `Validate` | 时间合法、同轨不重叠、actor 需 `shotId`、audio 需 `ref` |
| `Sample` | 采样时刻 t 的相机/角色/音频；角色按 `zIndex` 升序 |
| `FrameIndex` | `floor((t-start) × props.fps) % frames`，循环取模/非循环停末帧 |
| `MoveClip` | 只改 start，**保持时长** |
| `TrimClip` | 修整边缘，保证 `end > start` |
| `SnapClip` | 起点/终点吸附，**保持时长**（测试抓到过一版把终点固定住的 bug） |

**前端**（[DirectorView.tsx](frontend/src/ui/DirectorView.tsx)，10 个组件测试 + 19 个逻辑测试）：

标尺（按像素密度自动选步长，避免刻度挤成一片）、轨道头（类型图标 + 中文标签）、片段（按 start/end 定位，`flipH` 带镜像角标）、播放头、传输条（播放/停止/逐帧，步长用时间线 fps）、预览窗（显示当前生效的角色、动画帧号与相机 zoom）。

数据来自 Core 的 `artifacts/timeline`（含校验问题与动画帧数）。

## 画布子系统（M3）

概念板 + 分镜板 + 素材关系图三合一（docs/04 §1），既是人整理思路的地方，也是 **agent 可读写的文件契约**。

**三条硬约束**（都来自旧原型的实证缺陷）：

| 约束 | 为什么 |
|---|---|
| **语义与布局分离**：`canvas/boards/` 只有节点/边/引用，`canvas/editor/` 只有坐标 | agent 改语义不破坏排版；用户拖动不产生语义变更（因此不触发下游 stale） |
| **ID 用 ULID，永不复用** | 旧原型用 `len(nodes)+1`，删节点后 ID 复用导致边指向错误 |
| **引用完整性**：边/upstream 必须指向存在的节点 | 否则陈旧传播与导航都不可靠 |

**陈旧传播**（docs/04 §1.4）：

```
节点 B 记录 lastGeneratedFrom: { A: sha256(生成时的 A) }
当前 A 指纹 ≠ 记录值 → B 标记 stale，UI 显示 ⟳ + "从这里重新生成"
```

指纹 = 节点语义字段 + `ref` 文件内容哈希；文件缺失时以 `<missing>` 参与计算（缺失也是一种状态，不能让指纹变空）。

**MCP 工具**（agent 可直接读写画布，共 11 个工具）：

| 工具 | 用途 |
|---|---|
| `gameflow_canvas_get` | 读画板：语义 + 布局 + stale + 缺失引用 |
| `gameflow_canvas_upsert_node` | 按 id upsert 节点（ULID 校验、乐观并发、幂等） |
| `gameflow_canvas_check` | 只读校验：schema / 边引用 / upstream / ref 文件存在性 |

**前端** [`CanvasView.tsx`](frontend/src/ui/CanvasView.tsx)：节点卡片（类型角标 + `⟳` stale + `!` 缺失引用）、点选高亮上下游、"发给 agent"、"从这里重新生成"（**仅 stale 时可用**）。

M3 阶段只做"读 + 选 + 诊断"：拖拽写布局需要 xyflow 与写回 IPC，留待下一步；语义编辑走 MCP 工具（它带并发与幂等保护）。

## 帧动画查看器（M3）

面向"视频抽帧 → 序列帧"管线的专业查看器（docs/04 §3），阶段 8 的主要人工审阅界面。

**纯逻辑与渲染分离**（[frameInspector.ts](frontend/src/ui/frameInspector.ts) 21 个单测）：

| 推导 | 要点 |
|---|---|
| `parseAnimationConfig` | 宽松解析：坏条目跳过但**记录问题**，不静默吞数据错误 |
| `frameAt` | 按 fps 推算帧号；循环取模，非循环停在末帧 |
| `onionFrames` | 前 N 帧，循环时可跨过首帧 |
| `onionOpacity` | 越远越淡，限幅 0.05–0.5 |
| `qcVerdict` | 三项全达标才 pass；**缺指标 → unknown，不冒充达标** |
| `loopDiff` | 首尾帧逐像素比较；尺寸不同返回 null（不猜） |

**组件**（[FrameInspector.tsx](frontend/src/ui/FrameInspector.tsx)）：

- 动画下拉（帧数/fps）+ QC 三指标胶囊（阈值着色、缺数据显示"数据缺失"）
- 主画布：棋盘格背景（便于看抠像边缘）、**不缩放**保真实像素、放大时 `image-rendering: pixelated`
- 播放/暂停/逐帧/首帧，帧号指示；边界按钮正确禁用
- 洋葱皮（前 N 帧半透明叠加，循环可跨首帧）
- 锚点十字 + 基线（放大时显示，用于检查 `baseline_drift_px`）
- 胶片条：缩略图 + 当前帧高亮 + 点击跳转
- 「这帧有问题」→ 把帧号与提示交给上层（接入时进输入框）

**性能**：帧用 `<img>` 一次性渲染由浏览器缓存，播放只切索引——不每帧重建图片对象（旧原型每帧 `new Image()` 的教训）。

数据来自 Core 的 `artifacts/animation` 命令（读 `context/08_动画配置表.json` + `08_reports/report.json`）。

## L2 视觉验收（M3）

门禁第四层（L2）的基础设施，对应 docs/03 §6.4 的"拼图证据 + 视觉评分卡"。

**1. 拼图生成**（[internal/vision](internal/vision/sheet.go)，纯 Go 标准库）：

- 把多张图拼成一张 contact sheet，**逐字节确定性**（同输入必同输出，有测试）
- 图片顺序影响结果（帧序列有意义），`CollectImages` 按文件名排序
- **不缩放**：视觉验收要看原始像素，只做居中放置
- 缺图不失败：记入 `Missing` 让评审者知道证据不全
- 中性灰背景，便于看出抠像边缘

**2. 评分卡与判定**：

```go
type Scorecard struct {
    CheckID    string
    Dimensions map[string]int   // 0..3
    Anomalies  []Anomaly        // P0 | P1 | P2
    Verdict    string           // 由引擎计算，自报不一致即拒绝
}
```

判定规则：存在 P0 异常 **或** 任一维度 ≤ 1 → fail；否则 pass。与审查协议一致——**verdict 由引擎算，不信任自报**。

**3. MCP 工具**（真实握手验证，共 8 个）：

| 工具 | 用途 |
|---|---|
| `gameflow_vision_sheet` | 按 glob 收集图片并拼图，输出到 `evidence/stage-<n>/` |
| `gameflow_vision_submit` | 提交评分卡，落盘 `gameflow/evidence/stage-<n>/L2/<checkId>.json` |

**4. 缺卡的硬规定**（G8 落地）：声明了 L2 检查但没有评分卡 → 该检查 `error`，
**绝不当作通过**（有专门测试 `TestL2ResultsMapping`）。这让"视觉模型全程验收"从口号变成可执行的守卫。

**真实实测**（Claude Code，具备 `promptCapabilities.image=true`）：

```
vision/request → 视觉会话生成拼图（gameflow_vision_sheet）→ 看图 →
                 提交评分卡（gameflow_vision_submit）
gate/run → L2 fail（consistency 0 / frame_continuity 1 / matting_purity 0，4 条 P0 异常）
```

评审者的结论质量值得记录——它不只看图，还读了 PNG 头信息：

> 所有 6 帧 PNG 均为 color type 2（RGB），**不含 alpha 通道**……抠像流程等同于未执行
> 每帧像素均为单一纯色填充（1024/1024 像素同色）……不存在角色或精灵

我用纯色块伪造的"假精灵帧"被它准确识破，判 fail 是正确的。这说明
**视觉验收不是走过场**——它确实在核验证据的真实性。

**踩到的两个坑**：

1. jsonschema tag 里写了 `0=按图数自适应`，SDK 把 `0=` 当成单词赋值语法，
   **整个 MCP 服务器启动即 panic**（8 个工具全失效）。已改成自然语言。
2. `vision/request` 最初只允许 `gatable/reviewing`，而 L2 缺卡时门禁会 error、
   阶段状态不动 → **永远补不了卡，成了死锁**。改为"除 signed/running 外都允许"。

```bash
./scripts/real-vision-smoke.sh /tmp/gf-vision
```

## agent 请求签署（M2）

MCP 工具清单的最后一项：产出者声明"我这边好了，请人来看"。

| 工具 | 语义 |
|---|---|
| `gameflow_signoff_request(stage, summary)` | 只能对 **signable** 阶段调用；写 append-only 请求记录；**不推进状态机** |

**边界必须清楚**：请求 ≠ 签署。签署永远是人的动作（T12），agent 只能请求。
测试逐条断言了这一点：

- `reviewing` 阶段请求被拒（门禁+审查都还没通过）
- 请求后阶段仍是 `signable`、`signoff == nil`
- 请求记录落盘 `gameflow/signoffs/<stage>.requests.jsonl`
- `signoff/get` 能读到 `signoffRequest`（含 summary、gateRevision、warnings）

**过期判定**：请求记录带 `gateRevision`；若阶段门禁版本已前进（重跑过门禁），
旧请求视为过期（`PendingRequest` 会跳过），避免拿着旧证据催人签字。

前端证据卡显示「agent 请求签署 + 摘要 + 基于哪个 gateRevision」，
并明确提示"签署仍是你的动作，请先核对上方证据"——请求**不改变**签署按钮的可用条件。

## 用量与成本追踪（M2 / N6）

数据**全部来自 agent 上报**，不估算、不编造：

- token：ACP `PromptResponse.usage`（权威值）
- 费用：`usage_update` 通知里的 `cost`（agent 自己的计价）
- 累加进 `stages/<n>.json` 的 `usage` 字段，并发出 `agent.usage` 事件
- 项目级汇总：`usage/summary` 命令 → 按阶段 + 合计

**真实实测**（Claude Code，跑完阶段 1）：

```
用量事件: in=37929 out=7843 cost={"amount":1.358132,"currency":"USD"}
阶段 1:   in=37929 out=7843 cost=1.358132
合计:     in=37929 out=7843 cost=1.358132
落盘: stages/01.json → usage: {inputTokens:37929, outputTokens:7843, costUsd:1.358132}
```

前端 [`UsagePanel.tsx`](frontend/src/ui/UsagePanel.tsx)：按阶段列表 + 合计，`null` 显示 `—`
（区分"没上报"与"真的是 0"），无数据的阶段不占行。

## 并行可见性（M2）

主工作区一次只显示一个阶段的对话流，所以并行时必须让用户知道"另一条线在跑"：

- **并行提示条**（[ParallelBanner.tsx](frontend/src/ui/ParallelBanner.tsx)）：列出除当前阶段外
  仍在 `running` / `reviewing` 的阶段，显示状态、**最近一条对话内容**、**未读角标**，点击可跳转。
- **未读计数**：按"条目总数 − 上次查看时的条目数"计算，切到该阶段即清零。
- **阶段导航**：多个阶段可同时显示 `● 运行中`，`aria-current` 只标当前阶段。

三个推导都是纯函数（`pickParallelStages` / `lastLineOf` / `unreadCounts`），
共 19 个单测覆盖（含截断、空列表、负数保护、排序）。

## 真实并行实测（M2）

两个**真实 Claude 会话**同时跑并行组 `{4, 6}`：

```
阶段 4: reviewing (gate pass)
阶段 6: reviewing (gate pass)
事件: agent.event 4045 次（两个会话流式交错）、gate.reported 2、orchestrator.advanced 2
产出: 04_属性表/实体表/公式表/成长曲线/掉落经济表.csv + 06_角色设计/怪物设计/角色表.csv
门禁报告: gates/4/{1,2}.json、gates/6/{1,2}.json（互不污染）
```

两个回合交错完成：先 6 的 turn 结束 → 6 门禁 → 6 进 reviewing；再 4 的 turn 结束 → 4 门禁 → 4 进 reviewing。**按阶段分锁确实让它们并行了**。

一个实测教训：第一次并行时总等待时间不够（260s），进程被 SIGTERM，阶段 6 的回合被取消
（`haltedReason=cancelled`）。单独重跑阶段 6 只需 ~2 分钟就通过——所以那是**超时不是并行缺陷**。
脚本已把等待放宽到 420s，并在注释里写明这个坑。

```bash
./scripts/real-parallel-smoke.sh /tmp/gf-parallel
```

## 审查失败自动返工（M2）

审查判 FAIL 时不需要人再点一次：

| 转移 | 条件 | 自动副作用 |
|---|---|---|
| **T10** | 轮次 < MAX（3） | **自动把结构化意见回灌产出者**，agent 返工 → 自动门禁 → 重新审查 |
| **T11** | 轮次 ≥ MAX | 停在 `halted + needsHuman`，发 `review.escalated`，**不自动返工**（等人裁决） |

**这里有个容易漏的坑**（已修）：审查者通过 MCP 工具提交报告时，T9/T10/T11 是在
`gameflow-tools` **那个独立进程**里推进的，Core 的命令路径并不知情。
若不在 `review/request` 收尾处补上编排副作用，阶段会卡在 `running` 而 agent 收不到任何意见。
修复后 `consumeReviewOutcome` 按落地状态补动作：running→自动返工、halted+needsHuman→升级通知、signable→等人签署。

## 审查意见回灌（M2）

人看过证据后可以否决，把意见回灌给产出者：

```
signable          → T13 REDO     → running → agent 按意见改
halted+needsHuman → T2 START     → running → agent 按意见改（审查轮次耗尽后返工）
```

`revise/request` 的行为：

1. 按状态选转移（T13 / T2），守卫不满足则明确报错；
2. 从**最近一次结构化审查报告**拼出意见（P0/P1/P2 的 title/evidence/suggestion + warnings + summary），
   而不是让调用方手写文本——agent 拿到的是可执行清单；
3. 追加人的补充意见；
4. 发给 producer 会话（没有则新建），异步执行，不阻塞命令队列。

**真实实测**（Claude Code）：signable → T13 → 发出 **2151 字**结构化反馈 →
agent 按期修改（pitch 从 1200B 扩到 1664B 并补上"目标玩家画像"）→ 自动门禁 →
重新回到 `reviewing`（门禁历史 5 次、revision 8、`rounds.production=1`）。

前端：证据卡提供内联意见输入 +「按这些意见让 agent 修改」/「带意见修改」按钮
（内联而非弹窗，遵守 docs/05 I9「不用模态框」）。

```bash
./scripts/real-revise-loop.sh /tmp/gf-revise
```

## 自动编排（M1）

一条 prompt 就能把阶段推进到"等审查"，不需要外部逐条发命令：

```
用户发消息
  → 阶段若 idle/halted：自动 T1/T2 → running
  → agent 回合结束（stopReason=end_turn）
  → 自动 T3 → gatable
  → 自动跑门禁并落报告（L0/L1）
  → 自动 EVALUATE：全过 → T7 → reviewing；有失败 → T8 → halted(gate_fail)
```

- 跑在独立 goroutine，不阻塞事件桥；状态机写操作仍由 `stageMu` 串行化（单写者）。
- 事件里带 `auto: true`，UI/日志能区分"人点的"和"编排器自动做的"。
- 失败不会静默：门禁失败走 T8 停在 `halted` 并给出 `haltedReason`。

## 项目初始化（M1）

`project/init` 命令（前端"初始化项目"按钮）创建：

- `gameflow.yaml`：项目名、引擎与**精确版本**（禁浮动）、审查轮次上限、`autoRunGateAfterAgent`
- 十个阶段文档（`gameflow/stages/01.json … 10.json`），初始 `idle`

**幂等**：已存在的配置与阶段不会被覆盖，重复初始化安全。

## MCP 工具服务器（M1）

[`cmd/gameflow-tools`](cmd/gameflow-tools/main.go) 是给被驱动 agent 用的 MCP 服务器（stdio）：

| 工具 | 用途 | 读写 |
|---|---|---|
| `gameflow_project_status` | 十阶段总览（状态/标记/门禁结论） | 只读 |
| `gameflow_stage_get` | 阶段定义 + **检查要求清单** + 上游摘要 | 只读 |
| `gameflow_gate_run` | 跑一次 L0/L1 门禁并落报告（**不推进状态**） | 只落报告 |
| `gameflow_artifact_read` | 产出清单/摘要（前 2000 字符，省 token） | 只读 |
| `gameflow_review_submit` | 提交结构化审查报告 → 驱动 T9/T10/T11 | 写 |

- 写工具都接受 `requestId`，同 ID 同输入重放、不同输入冲突（Project Store 保证）。
- 工具实现是普通 Go 方法（可直接单测），MCP 只是薄适配层。
- **Core 会把工具服务器交给 agent**：`gameflow-core --tools-bin <path>` 时，`session/new` 带上
  `mcpServers: [{name:"gameflow", command:"gameflow-tools", args:["--project", root]}]`。

```bash
go run ./cmd/gameflow-tools --project .      # 独立运行（stdin/stdout 走 MCP）
```

## 对话流（M1）

把 Round 1 的 `internal/acpclient` 真正接到产品上：

| Core 命令 | 行为 |
|---|---|
| `session/open` | 在已连接 agent 上开阶段会话（同阶段复用），并启动事件桥 |
| `session/prompt` | **异步**发起一轮：立即返回，流式事件与结束事件走 `core/event` |
| `session/cancel` | 取消当前 turn（不是暂停） |
| `session/permission/respond` | 回应挂起的权限请求；`optionId` 为空即拒绝 |

事件（`core/event`）：

- `agent.event`：`agent_message_chunk` / `agent_thought_chunk` / `tool_call` / `tool_call_update` / `plan` / `notice`
- `agent.turn`：一轮结束（`stopReason`）
- `agent.permission`：权限卡片（agent + 标题 + 选项），**无回应/超时按拒绝**
- `session.opened`、`agent.turn.started`

两个关键设计：

1. **`session/prompt` 必须异步**：IPC 命令是 FIFO 串行的，若在处理器里同步等整轮，取消与权限裁决命令永远排不到，直接死锁。
2. **`agent.turn` 必须最后到**：acpclient 在 `Prompt` 返回前把 `EventTurnEnd` 投入同一事件通道，Core 按通道顺序转发。曾经它是先到的（Prompt 返回即发），UI 会先看到"回合结束"再看到消息——有专门的顺序测试守着。

前端 [`ConversationView.tsx`](frontend/src/ui/ConversationView.tsx) + 纯 reducer [`conversation.ts`](frontend/src/ui/conversation.ts)：流式消息按 chunk 拼接、思考折叠、工具调用与计划成条、权限卡（允许/拒绝）、输入区与"立即打断"。

## 前端（M1）

三栏工作区（docs/05 §3.1）：**阶段导航 | 主工作区 | 证据卡**。

- **阶段导航**（[StageNav.tsx](frontend/src/ui/StageNav.tsx)）：按里程碑分组、进度计数、状态三重编码（图标 + 颜色 + 文字）、`⟳` stale / `⚠` needsHuman 角标、依赖未签署时锁定并说明缺哪个上游。
- **证据卡**（[EvidenceCard.tsx](frontend/src/ui/EvidenceCard.tsx)）：L0/L1/L2 分层结论与逐项检查、审查维度点阵与 P0/P1 问题、**canSign 五条件检查表**、警告逐条勾选后才允许签署；已签署展示 `gateRevision` 与 `baselineHash`。
- 动作：`运行门禁`（`gate/run`）、`签署`（`signoff/sign`）。审查报告由独立审查会话说 agent 提交，UI 只展示（`review/get`）。
- 组件是**纯展示 + 纯推导**（`deriveStageRows` / `canSignChecks` 可独立测试），数据全部来自 Core 的 IPC，不直接读协议字节。

```bash
cd frontend && pnpm test    # 27 个 Vitest 用例（jsdom）
cd frontend && pnpm build   # tsc + vite
```

> Wails 壳仍是唯一未实现项（本机缺 `libgtk-3-dev` / `libwebkit2gtk`）：它只负责"开窗口 + 起 Core + 转发 NDJSON 行到 `window.__GAMEFLOW_BRIDGE__`"，契约见 [wails.ts](frontend/src/bridge/wails.ts)。

## 影响分析（M1）

[`internal/impact`](internal/impact/analyze.go) 把"回归"从"重跑所有检查"改成**证据失效分析**（docs/03 §5）：

1. **定位**：`context/0N_*` → 产出属于阶段 N
2. **依赖闭包**：按 [docs/03 §1.1](docs/03-工作流引擎设计.md) 的阶段图传播
   （1→2→3；3→4/6；4→5；6→7→8；5+8→9；9→10；8→7 是重做回路，不参与传播）
3. **处置**：下游 `signed` → **T17 撤销签署**（写账本 `revoked`）；其余 → **T16 标 `stale`**
4. **受影响检查项**：只列出声明依赖了变更文件的检查（`dependsOn` 由 `Paths`/`Pattern` 表达）

**内容寻址基线**（签署时写入，`gameflow/baseline/<stage>/<hash>/`）：

```
manifest.json  { files: {path → sha256}, checks: {id → status}, gateRevision, signedAt }
report.json    当时的 GateReport 副本
```

- 基线不可变，只增不改；`ContentHash` 对"路径排序后的 path+hash"折叠，与 map 顺序无关
- 未指定变更文件时，自动与基线做差集（含删除）
- 撤销原因严格二分：自身产出变更 → `integrity_check_failed`；下游受上游影响 → `upstream_changed`
- **闭环**：撤销后重跑门禁，若仍全过 → `Recheck` 把 `currentGate` 指向新报告并清除 `stale`
  （状态不变），随后可重新签署并绑定新的 `gateRevision`

Core 命令 `impact/analyze`（可选 `changedFiles`）：一次完成分析 + 状态转移 + 账本留痕，返回受影响阶段、受影响检查项与转移列表。

## Project Store 用法

```go
s, err := projectstore.Open(projectRoot)   // 根目录须已存在
defer s.Close()

out, err := projectstore.Write(ctx, s, projectstore.WriteInput{
    DocID:            "gameflow/stages/4.json",
    RequestID:        "01J...ULID",
    InputHash:        sha256Hex(requestPayload),  // 幂等判定依据
    ExpectedRevision: &rev,                        // 乐观并发；nil = 不校验
}, &Stage{SchemaVersionValue: 1}, func(d *Stage) error {
    d.Status = "running"
    return nil
})
switch out.Status {
case projectstore.StatusOK:            // 已写（out.Replayed 表示幂等重放）
case projectstore.StatusRevisionConflict:   // 确定未写 → 重读合并重试
case projectstore.StatusRequestIDConflict:  // 确定未写 → 换 requestId
case projectstore.StatusUnknown:       // 不确定 → 重读确认，不要盲目重试
}
```

落盘顺序是 `pending 日志 → tmp → fsync → rename → dir fsync → ok 日志`。
崩溃停在 pending 时，同一个 requestId 会返回 `applied:unknown`，绝不假装成功。

## 架构约束（测试强制）

1. **ACP SDK 只允许出现在 `internal/acpclient/**` 与 `cmd/mock-acp-agent`**。
   上层只依赖 `internal/acpclient` 暴露的领域类型（`AgentEvent` / `TurnResult` …）。
   违反即由 `TestNoSDKLeak` 失败。
2. **协议 → 领域**的映射只有一处：`internal/acpclient/protocol/v1`。
3. 客户端**不声明** `fs/*`、`terminal/*` 能力：agent 用自己的文件与 shell 工具，
   我们不成为它的文件系统代理（docs/02 §3.3 D3）。
4. 权限请求**没有策略即拒绝**，超时也按拒绝（不按允许）处理（docs/00 P5）。
5. **磁盘写入只有一条路**：所有对 `gameflow/` 与 `canvas/` 的读写都经 `internal/projectstore`；
   路径必须相对项目根且解析后仍在根内（拒绝 `..` 与逃逸的符号链接）。

## mock agent 脚本语法

`--script` 指向 JSON：

```json
{
  "capabilities": { "image": true, "loadSession": true, "mcpHttp": true, "resume": true, "close": true },
  "responses": {
    "session/prompt": [
      { "script": "emit thought '…'; emit tool_call read; delay 200; emit message '完成'; end_turn" }
    ]
  },
  "faults": { "crashOn": "session/prompt#3", "errorCodeOn": { "session/new": -32603 } }
}
```

脚本命令（以 `;` 分隔）：

| 命令 | 作用 |
|---|---|
| `emit thought '文本'` | 发送思考块 |
| `emit message '文本'` | 发送消息块 |
| `emit tool_call <kind>` | 发送工具调用 |
| `emit plan 'a' 'b'` | 发送计划 |
| `permission '标题'` | 向客户端发起权限请求 |
| `delay <毫秒>` | 等待（期间响应取消） |
| `end_turn` / `refuse` / `cancel` | 结束并返回对应 stopReason |

`responses.<method>` 是数组：第 N 次调用用第 N 段脚本，超出后重复最后一段。
`faults.crashOn` 形如 `"session/prompt#3"`，命中时进程直接退出（模拟崩溃）。

## 证据完整性加固（本轮修复）

审查发现的三个**完整性漏洞**，都用真实 IPC 路径复现并修复。

### 1. `stage/apply` 接受自报的守卫事实 → 可绕过引擎

`stage/apply` 是通用事件入口。修复前它**直接采用调用方载荷里的 `gate` / `review` 结论**：

```
stage/apply EVALUATE {"gate":{"overall":"pass","revision":99}}
  → 阶段推进到 reviewing，而磁盘上根本没有 gates/1/99.json
stage/apply REVIEW_END {"review":{"verdict":"pass"}}
  → 阶段推进到 signable，而 reviews/1/r1.json 不存在
signoff/sign
  → 读不到报告时 `if rerr == nil` 静默跳过警告校验 → 签成 signed
```

这条链把 G6「证据落盘先于状态推进」和 G7「不能自证」一起击穿了。

**修复**：EVALUATE / REVIEW_END 的守卫事实**只能从磁盘派生**
（`latestGateFacts` / `latestReviewFacts`）；缺报告直接 RPC 拒绝。
签署前 `requireSignoffEvidence` 强制校验门禁报告与审查报告都存在。
回归守卫 `TestEvidenceIntegrityGuards` 逐条断言三条路径都被拦。

### 2. `review/request` 同步 `Prompt` 阻塞命令队列

`review/request` 在 IPC 处理器里**同步**等待整轮审查结束，而命令是 FIFO 串行的。
实测：reviewer 回合 delay 4s 时，紧接着发的 `ping` 被卡了 **4.007 秒**。
这正是 `vision/request` 早已修过、但 `review/request` 漏掉的坑。

**修复**：改为 `go func` 异步发起（与 `vision_request.go` 对齐），命令立即返回。
复核后同场景 ping 延迟降到 **0.001s**。

### 3. `maxReviewRounds` 配置在审查入口失效

`review/submit` 与 MCP `ReviewSubmit` 都硬编码 `const maxReviewRounds = 3`，
`config/set` 写进 yaml 的值只有 `run/milestone` 读——配置"看起来生效，换条路径就失效"。

**修复**：两处都改读 `projectConfig().Limits.MaxReviewRounds`（MCP 侧同一来源、同一缺省）。

### 顺带清理

- 删掉每次写门禁都刷 stderr 的遗留调试输出 `[G] %p`；
- 删掉 `consumeReviewOutcome` 里无意义的空锁对；
- `review/request` / `vision/request` 的默认 agent 走 `agentForRole`，不再死回退 `"mock"`。

## AI 引导规范与流程设施

### 机器可读的下一步指引（`guidance`）

`gameflow_stage_get` 的返回新增 `guidance` 字段，把"当前环节 → 下一步动作"
显式给出，agent 不再需要自己推理"现在该做什么"：

| phase | action |
|---|---|
| `produce` | 按 `outputs` 补产出 → `gate_run` |
| `selfcheck` | `gate_run` |
| `wait` / `wait_review` | `none`（等，别重复发起） |
| `sign_wait` | `signoff_request` |
| `done` | `none` |
| `blocked` | `none`（上游未签署） |

`guidance.outputs` 直接列出该阶段**必须产出的路径**，agent 照抄即可、不必猜。
映射逻辑集中在 `guidanceFor`，有 `TestStageGetGuidance` 逐状态断言。

### AGENTS.md 补全

随项目分发的 `gameflow/AGENTS.md` 新增「开工前先读 guidance」与
「十阶段产出路径速查」两节——把"该写哪个文件"从隐性知识变成显式清单。

## 界面交互与布局（本轮）

| 改进 | 说明 |
|---|---|
| **阶段引导卡** | idle 阶段不再空白：展示目标 / 输入 / 产出 / 检查 + 「开始此阶段」「先和 agent 讨论」 |
| **底部状态栏** | 一眼回答"谁连着、哪个阶段在跑、跑了多久、几个在等你"（V3） |
| **未读角标接线** | StageNav 真正显示未读计数（此前算出来却未用） |
| **琥珀 = 轮到你了** | 待签署 / 需人工裁决 / 权限请求的阶段用琥珀描边 + 脉冲，不与非读混淆 |
| **下一步提示** | 阶段头部显示当前状态的"接下来会发生什么"，不需切视图 |
| **快捷键补齐** | `Ctrl+\` 折叠侧栏、`Ctrl+[` 折叠导航、`Ctrl+.` 暂停、`Esc` 取消、`Alt+↑/↓` 跳需处理阶段 |
| **新增测试** | StageGuide（引导卡）、未读/需处理、formatElapsed、nextStepHint；前端共 310 用例 |

## 事件管线与完整交互流程（本轮）

### 修掉一条"静默吞事件"的断层

前端此前**只在 `agent.event` 分支里**调用 `notificationFromEvent`，于是
`gate.reported` / `review.completed` / `signoff.signed` / `review.escalated` /
`agent.disconnected` / `gate.error` / `milestone.stopped` 这些**顶层编排事件全被静默吞掉**：

- docs/05 §9 的四级通知形同虚设（通知中心永远是空的）；
- docs/05 §4.2.1 的"编排事件内联系统卡片"也不存在（对话流只有 agent 说话）。

**修复**：所有顶层事件统一走 `notificationFromEvent`（通知）与
`orchestrationFromEvent`（对话流卡片）。卡片按**事件发生顺序**追加，能表达
"返工两轮就是两张门禁失败卡"——这是拉取式卡片做不到的，二者按类别去重后共存。

真实 Core 探针确认字段齐全：
```
gate.reported     {stageId:1, overall:pass}
review.completed  {stageId:1, verdict:pass}
signoff.signed    {stageId:1, transition:T12}
```

### agent 请求签署此前完全不可见

agent 调 `gameflow_signoff_request` 写的是 `signoffs/<n>.requests.jsonl`，
store watcher 只认 `<n>.jsonl`，于是**请求落盘了但界面无任何提示**。
新增 `signoff.requested` 事件（watcher 识别 `.requests.jsonl` 广播），
前端映射为 **action 级通知**（琥珀"轮到你了"）+ 对话流卡片（带"去核对并签署"）。

### 时序与状态可见性

| 改进 | 说明 |
|---|---|
| 运行计时冻结 | `agent.turn` 结束记录 `stageEndedAt`，状态栏计时停止上涨（此前 turn 结束后仍在涨） |
| 回合开始即置运行 | `agent.turn.started` 置 `running` 并重置计时（不再只靠本地乐观置位） |
| 引导卡只在真空白时出现 | 一旦有对话记录就不再显示引导卡，避免把进行中的阶段误当空状态 |

### 交互流程补全

| 组件 | 作用 |
|---|---|
| **OnboardingPanel** | 首次使用向导：说清"不自带 AI、需接 ACP agent"→ 初始化项目 → 连接 agent（三步完成态可见） |
| **MilestoneRunner** | "运行到里程碑"先出范围预览浮层：将执行的阶段、`{4,6}` 并行关系、停下条件、用量/费用上限（替换裸调） |
| **编排卡片就地动作** | 门禁失败→查看诊断；审查失败/升级→带意见返修；审查通过/请求签署→去核对签署（I5：就地完成） |
| **权限卡增强** | 显示触发工具名、提示"超时按拒绝处理"（无回应≠允许） |
| **核心断开横幅** | 断线后操作会立即失败，主区域显著提示原因与处置（不再只靠顶栏小字） |

---

## License

[MIT](LICENSE) © 2026 asdshuaishuai
