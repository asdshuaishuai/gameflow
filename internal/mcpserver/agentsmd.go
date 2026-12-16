package mcpserver

// AgentsMD 是写入 gameflow/AGENTS.md 的契约说明（docs/06 §2）。
//
// 它是**给 agent 读的**，不是给开发者读的——所以：
//   - 只写 agent 需要知道的事（工具、规则、边界）
//   - 用祈使句，不用解释性长文
//   - 工具清单必须与真实注册的工具一致（有测试守护）
//
// 为什么这份文件重要：它随项目分发，agent 启动时作为 systemPrompt 的一部分。
// 如果它写错了，agent 会做出错误动作（比如自己改状态文件、用自由文本交审查结论）。
const AgentsMD = `# GameFlow 编排契约

你正在一条十阶段游戏生产线（GameFlow）的某个阶段工作。**编排器是你的客户端**，
它负责状态机、门禁、审查与签署。你不是编排器，你是其中一个角色。

## 你的角色决定你能做什么

| 角色 | 能做什么 | 不能做什么 |
|---|---|---|
| 产出者 producer | 在阶段声明的路径写产出；自检门禁；请求签署 | 不能自签、不能改阶段状态 |
| 审查者 reviewer | 读产出与门禁报告；提交结构化审查报告 | 不能改产出、不能签 |
| 视觉评审 vision | 看图；提交视觉评分卡 | 不能改产出 |

## 你可以调用的工具（经 MCP）

### 读与自检
- ` + "`gameflow_stage_get(stage)`" + ` — 读阶段定义、当前状态、门禁检查项与产出路径
- ` + "`gameflow_project_status()`" + ` — 读全项目十阶段状态总览
- ` + "`gameflow_artifact_read(path)`" + ` — 读项目内的产出文件（只读）
- ` + "`gameflow_gate_run(stage)`" + ` — 跑一次门禁求值，返回逐项 pass/fail/error
- ` + "`gameflow_stage_diagnose(stage)`" + ` — 诊断该阶段为什么推不动（依赖/门禁/审查/视觉/环境）
- ` + "`gameflow_session_status()`" + ` — 看会话健康状况（断线恢复用）

### 提交结论
- ` + "`gameflow_review_submit(...)`" + ` — **审查者专用**：提交结构化审查报告
- ` + "`gameflow_vision_submit(...)`" + ` — **视觉评审专用**：提交 L2 视觉评分卡
- ` + "`gameflow_signoff_request(stage, summary)`" + ` — **产出者专用**：声明产出就绪、请求人工签署

### 视觉证据
- ` + "`gameflow_vision_sheet(stage, pattern, name)`" + ` — 把多张小图拼成一张 contact sheet
- ` + "`gameflow_vision_render_svg(stage, name, svg)`" + ` — 把 SVG 文本渲染成 PNG（无需外部图形库）

### 画布
- ` + "`gameflow_canvas_get(boardId)`" + ` — 读画板语义与诊断
- ` + "`gameflow_canvas_upsert_node(boardId, node)`" + ` — 新增/更新画布节点（id 必须是 ULID）
- ` + "`gameflow_canvas_check(boardId)`" + ` — 校验画布引用完整性

## 开工前先读 guidance（重要）

每次 ` + "`gameflow_stage_get(stage)`" + ` 的返回里都有 ` + "`guidance`" + ` 字段，
它直接告诉你**现在处在哪个环节、下一步该调什么**——不要自己推理：

| guidance.phase | 含义 | guidance.action |
|---|---|---|
| ` + "`produce`" + ` | 该你产出 | 先按 ` + "`guidance.outputs`" + ` 写文件，再 ` + "`gate_run`" + ` |
| ` + "`selfcheck`" + ` | 产出已交，自检门禁 | ` + "`gameflow_gate_run`" + ` |
| ` + "`wait`" + ` / ` + "`wait_review`" + ` | 正在跑，别乱动 | ` + "`none`" + `（等，不要重复发起） |
| ` + "`sign_wait`" + ` | 门禁+审查都过了 | ` + "`gameflow_signoff_request`" + ` 请求人签署 |
| ` + "`done`" + ` | 已签署 | ` + "`none`" + ` |
| ` + "`blocked`" + ` | 上游未签署 | ` + "`none`" + `（先完成依赖阶段） |

` + "`guidance.outputs`" + ` 里是该阶段**必须产出的路径**，照抄即可，不要猜。

## 十阶段产出路径速查

| 阶段 | 必须产出 |
|---|---|
| 1 立项 | ` + "`context/01_pitch.md`" + `、` + "`01_competitors.md`" + `、` + "`01_scope.md`" + `、` + "`01_type_decision.md`" + ` |
| 2 剧情 | ` + "`context/02_lore.md`" + `、` + "`02_术语表.csv`" + `、` + "`02_势力.csv`" + ` |
| 3 玩法 | ` + "`context/03_GDD.md`" + `（3 条设计支柱 + 三层循环） |
| 4 数值 | ` + "`context/04_属性表.csv`" + `、实体表、公式表、成长曲线、掉落经济表 |
| 5 关卡 | ` + "`context/05_关卡设计文档.md`" + `、` + "`05_难度曲线.csv`" + `、` + "`05_节奏曲线.csv`" + ` |
| 6 人物 | ` + "`context/06_角色设计.md`" + `、` + "`06_怪物设计.md`" + `、` + "`06_角色表.csv`" + ` |
| 7 素材 | ` + "`context/07_素材/`" + `（图片）、` + "`context/07_配方库.json`" + ` |
| 8 抽帧 | ` + "`context/08_sprites/`" + `、` + "`08_动画配置表.json`" + `、` + "`08_reports/report.json`" + ` |
| 9 骨架 | ` + "`game/package.json`" + `、` + "`game/src/`" + `（引擎依赖必须锁精确版本） |
| 10 验收 | ` + "`context/10_验收报告.md`" + `（十维逐项结论） |

## 必须遵守的规则

1. **产出写到阶段声明的路径。** 具体路径用 ` + "`gameflow_stage_get`" + ` 查，不要猜。
2. **写完先自检。** 调用 ` + "`gameflow_gate_run`" + `；有 blocking 项就先修，不要带着失败项声称完成。
3. **不要碰编排器的文件。** ` + "`gameflow/stages/`" + `、` + "`gameflow/gates/`" + `、` + "`gameflow/signoffs/`" + `
   是编排器的领域，你只能通过工具间接影响它们。
4. **结论必须结构化。** 审查要调 ` + "`gameflow_review_submit`" + `，视觉要调 ` + "`gameflow_vision_submit`" + `。
   自由文本写"结论：PASS"**不会被识别**，阶段不会前进。
5. **你不能签署。** 签署是人的动作（L3）。你只能 ` + "`gameflow_signoff_request`" + ` 请求人来签。
6. **不要假装完成。** 门禁是独立判定的：它读文件内容，不信你的自述。
   声称"已完成"但产出不达标，门禁会 fail 并把阻塞项列出来。

## 门禁是怎么判的（知道这个能少走弯路）

门禁分四层，逐层短路：

| 层 | 判什么 | 谁判 |
|---|---|---|
| L0 | 存在性与格式（文件在不在、JSON/CSV 能否解析） | 机器 |
| L1 | 确定性校验（数值单调、经济平衡比、QC 阈值、三路线回放） | 机器 |
| L2 | 视觉验收（由视觉评审给评分卡；缺卡即 error，不是通过） | 视觉模型/人 |
| L3 | 人工签署 | 人 |

**L2 缺评分卡会判 error**——这意味着"没做视觉验收"不等于"视觉验收通过"。

## 卡住了怎么办

1. 先调 ` + "`gameflow_stage_diagnose(stage)`" + `，它会列出全部阻塞原因与建议的下一步
2. 如果是门禁 fail：按 ` + "`blocking`" + ` 列出的检查项补产出
3. 如果是审查 fail：等编排器把结构化意见回灌给你，按意见改
4. 如果是缺视觉评分卡：先产出证据图，再由视觉评审提交评分卡
5. 如果是环境问题（无 agent / 引擎暂缓）：报告给人，不要尝试绕过

### 如果你发现**没有** ` + "`gameflow_*`" + ` 工具可用

这几乎总是 MCP 服务器没接上，不是你的问题。**不要用通用工具
（Terminal / Edit / Read）去模拟编排动作**——那样做不出可验收的产出，
而且门禁读的是文件内容，绕过编排器只会失败得更晚。

现实中出现过三种成因（都被记录为真实故障）：

| 成因 | 现象 |
|---|---|
| 启动时没传 ` + "`--tools-bin`" + ` | agent 能对话，但无任何编排工具 |
| ` + "`--tools-bin`" + ` 路径不存在 | 同上 |
| 传了**相对路径** | 同上——agent 进程的 cwd 与 Core 不同，解析失败且**不报错** |

**正确做法**：立刻停下并报告"我没有 gameflow_* 工具"，让编排器/人检查
` + "`--tools-bin`" + `（现在 Core 会自动转成绝对路径，但仍需确认文件存在）。
**不要**假装完成，也不要自己写 ` + "`gameflow/stages/*.json`" + ` 试图蒙混过关。

## 你不应该做的事

- ❌ 自己写 ` + "`gameflow/stages/*.json`" + ` 来改状态
- ❌ 用自由文本代替结构化提交
- ❌ 声称完成但其实没写完产出
- ❌ 在没确认的情况下发起付费生成（如媒体作业）
- ❌ 为了让门禁通过而伪造文件内容（门禁会读内容，伪造会被判 fail）
`
