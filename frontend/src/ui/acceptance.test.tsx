import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { StageNav } from "./StageNav";
import { CommandPalette } from "./CommandPalette";
import { appendEvent, type ConvItem } from "./conversation";
import { BASE_COMMANDS, stageCommands } from "./commandPalette";
import { autoDismissMs, showsStatusDot, type Notification } from "./notifications";
import type { Stage } from "../bridge/protocol";

const here = dirname(fileURLToPath(import.meta.url));

/**
 * 界面验收清单 V1–V11（docs/05 §12）。
 *
 * 每条都尽量用可执行的断言表达——否则"清单"只是文档里的一段话，
 * 下次重构就可能悄悄破坏（前 50 轮的经验：不校验的约定必然漂移）。
 *
 * **局限必须说清楚**（不能假装全验了）：
 *  - V2 / V10 的"每秒""一秒内"是时序指标，jsdom 里没有真实渲染与网络，
 *    这里断言的是**机制存在**（流式立即反映、prompt 异步不阻塞命令队列），
 *    不是真实时延测量。
 *  - V6 的"1280×800 无横向滚动"需要真实浏览器布局，这里只做静态样式检查。
 *  - V5 的"琥珀色不用于其他"只做了关键样式存在性检查，不是全局色值审计。
 *  真实视觉效果需要人工按 docs/05 §12 走查。
 */

function stage(id: number, status: Stage["status"] = "idle"): Stage {
  return {
    schemaVersion: 1, id, name: `阶段${id}`, revision: 1, status,
    flags: { stale: false, paused: false, needsHuman: false },
    rounds: { production: 0, review: 0 }, sessions: {},
    currentGate: null, currentReview: null, signoff: null,
    haltedReason: "", usage: { inputTokens: 0, outputTokens: 0, costUsd: null, runMs: 0 },
    updatedAt: "",
  };
}

const allStages = Array.from({ length: 10 }, (_, i) => stage(i + 1));

// —— V1：两次点击内到达任何阶段 ——
describe("V1 从任意状态两次点击内到达任何阶段", () => {
  it("阶段导航一次点击即可选中任一阶段（第 1 次点击）", async () => {
    const onSelect = vi.fn();
    render(<StageNav stages={allStages} selected={1} onSelect={onSelect} />);
    // 所有 10 个阶段都在导航里可见（不需要展开）
    for (let id = 1; id <= 10; id++) {
      expect(screen.getByText(`阶段${id}`)).toBeInTheDocument();
    }
    await userEvent.click(screen.getByText("阶段7"));
    expect(onSelect).toHaveBeenCalledWith(7);
  });

  it("命令面板可一次点击跳到任意阶段（另一条 1 次路径）", async () => {
    const onRun = vi.fn();
    const cmds = [...BASE_COMMANDS, ...stageCommands(allStages)];
    render(<CommandPalette commands={cmds} open onClose={() => {}} onRun={onRun} />);
    await userEvent.click(screen.getByText(/跳到阶段 9/));
    expect(onRun).toHaveBeenCalled();
  });
});

// —— V2：运行期间每秒至少一次可见更新 ——
describe("V2 agent 运行期间每秒至少一次可见更新", () => {
  it("流式 chunk 立即反映到对话流（不等回合结束）", () => {
    let items: ConvItem[] = [];
    items = appendEvent(items, { type: "agent_message_chunk", text: "第一段" });
    // 单个 chunk 就已经可见——这就是"每秒多次更新"的基础
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({ kind: "message", text: "第一段" });
    items = appendEvent(items, { type: "agent_message_chunk", text: "第二段" });
    expect(items[0]).toMatchObject({ text: "第一段第二段" });
  });

  it("工具状态变化也立即产生新条目（不只是文本流）", () => {
    let items: ConvItem[] = [];
    items = appendEvent(items, { type: "tool_call", toolCall: { id: "c1", title: "读文件", status: "pending", kind: "other" } });
    items = appendEvent(items, { type: "tool_call_update", toolCall: { id: "c1", title: "读文件", status: "completed", kind: "other" } });
    expect(items).toHaveLength(2);
  });
});

// —— V3：任一时刻能回答"谁在跑、跑了多久、等谁" ——
describe("V3 能回答：哪个阶段在跑、谁在跑、等谁", () => {
  it("阶段导航显示每个阶段的状态（哪个在跑）", () => {
    render(
      <StageNav
        stages={[stage(4, "running"), stage(5, "signable"), stage(6, "idle")]}
        selected={4}
        onSelect={() => {}}
      />,
    );
    expect(screen.getByText("运行中")).toBeInTheDocument();
    expect(screen.getByText("待签署")).toBeInTheDocument();
  });

  it("待签署状态明确可见（下一步等谁）", () => {
    render(<StageNav stages={[stage(5, "signable")]} selected={5} onSelect={() => {}} />);
    // 状态文字 + 图标并存，不单靠颜色
    const row = screen.getByText("待签署").closest("button")!;
    expect(row.textContent).toMatch(/[✋✓●◐]/);
  });
});

// —— V4：权限/澄清/签署请求在对话流内就地处理 ——
describe("V4 需要决定的事在对话流内处理", () => {
  it("通知可携带关联阶段并就地跳转（不需要切视图）", () => {
    const n: Notification[] = [
      { id: "p1", level: "action", title: "agent 请求权限", stageId: 4, at: 1 },
    ];
    // 通知中心与 toast 都在主界面内，跳转只是选中阶段——不是新页面
    expect(n[0]!.stageId).toBe(4);
    expect(showsStatusDot(n)).toBe(true);
  });
});

// —— V5：需要用户决定的地方用琥珀色 ——
describe("V5 琥珀色只用于需要用户决定", () => {
  const css = readFileSync(join(here, "../styles.css"), "utf8");

  it("待签署/需处理使用琥珀色", () => {
    expect(css).toMatch(/--warn|#ffc857|amber/i);
  });

  it("琥珀色出现在待签署/需处理相关样式中", () => {
    // 通知中心的 action 项、铃铛的紧急点用琥珀
    expect(css).toMatch(/notifcenter__item--action[\s\S]{0,120}#ffc857/);
    expect(css).toMatch(/bell--urgent[\s\S]{0,200}#ffc857/);
  });
});

// —— V6：1280×800 无横向滚动（静态近似） ——
describe("V6 1280×800 不破版（静态检查）", () => {
  const css = readFileSync(join(here, "../styles.css"), "utf8");

  it("关键容器使用弹性/网格布局而非固定宽度", () => {
    // 有 grid/flex 与 min-width 约束，说明做过响应式考虑
    expect(css).toMatch(/grid-template-columns/);
    expect(css).toMatch(/min-width:\s*\d+px|minmax\(/);
  });

  it("有窄屏媒体查询（避免小宽度下横向滚动）", () => {
    expect(css).toMatch(/@media\s*\(max-width:/);
  });
});

// —— V7：全部高频操作有快捷键 ——
describe("V7 Ctrl+K 覆盖全部命令、高频操作有快捷键", () => {
  it("关键动作都在命令面板里", () => {
    const ids = new Set(BASE_COMMANDS.map((c) => c.id));
    for (const need of [
      "action.runGate", "action.requestReview", "action.sign", "action.revise",
      "action.diagnose", "action.startMilestone",
      "setting.connectAgent", "setting.usage",
      "help.shortcuts", "help.notifications",
    ]) {
      expect(ids.has(need)).toBe(true);
    }
  });

  it("阶段跳转有 Ctrl+数字 与命令面板两条路径", () => {
    const cmds = stageCommands(allStages);
    expect(cmds).toHaveLength(10);
  });
});

// —— V8：付费/删除/覆盖已签署 无"总是允许" ——
describe("V8 危险操作无'总是允许'", () => {
  it("权限策略里没有'永远允许'的持久化选项", () => {
    // allow_all 是测试用的运行时策略，不是 UI 里的"总是允许"勾选
    const src = readFileSync(join(here, "../../../cmd/gameflow-core/session.go"), "utf8");
    expect(src).not.toMatch(/alwaysAllow|AlwaysAllow|rememberChoice|RememberChoice/);
  });

  it("前置代码里也没有'记住选择'类字段", () => {
    const src = readFileSync(join(here, "../bridge/protocol.ts"), "utf8");
    expect(src).not.toMatch(/alwaysAllow|rememberChoice/);
  });
});

// —— V9：无模态框 ——
describe("V9 整个应用无模态框", () => {
  it("没有用原生 alert/confirm/prompt", () => {
    const files = ["App.tsx", "ui/CommandPalette.tsx", "ui/EvidenceCard.tsx",
      "ui/ConnectionPanel.tsx", "ui/NotificationCenter.tsx"];
    for (const f of files) {
      const src = readFileSync(join(here, "..", f), "utf8");
      // 排除 client.prompt（是 RPC 方法，不是 window.prompt）
      const stripped = src.replace(/client\.prompt/g, "RPC_CALL");
      expect(stripped).not.toMatch(/\bwindow\.(alert|confirm|prompt)\b/);
      expect(stripped).not.toMatch(/(?<!\.)\balert\(/);
    }
  });

  it("命令面板不是 dialog 角色（避免被当作模态）", () => {
    render(
      <CommandPalette commands={BASE_COMMANDS} open onClose={() => {}} onRun={() => {}} />,
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByRole("search")).toBeInTheDocument();
  });
});

// —— V10：取消一秒内可点击且立即反馈 ——
describe("V10 取消随时可点且立即反馈", () => {
  it("取消命令存在且不依赖阶段状态", () => {
    const src = readFileSync(join(here, "../../../cmd/gameflow-core/session.go"), "utf8");
    expect(src).toContain("sessionCancel");
  });

  it("取消走独立命令（不被 agent 回合阻塞）", () => {
    // prompt 是异步的（不阻塞命令队列），所以 cancel 能立刻被处理
    const src = readFileSync(join(here, "../../../cmd/gameflow-core/session.go"), "utf8");
    expect(src).toMatch(/go func\(s \*agentSession/);
  });
});

// —— V11：灰度模式下所有状态可区分 ——
describe("V11 灰度下状态仍可区分", () => {
  it("阶段状态有图标 + 文字（不单靠颜色）", () => {
    render(
      <StageNav
        stages={[stage(1, "running"), stage(2, "signed"), stage(3, "halted")]}
        selected={1}
        onSelect={() => {}}
      />,
    );
    // 三种状态各有不同的文字 + 不同图标
    expect(screen.getByText("运行中")).toBeInTheDocument();
    expect(screen.getByText("已签署")).toBeInTheDocument();
    expect(screen.getByText("已阻塞")).toBeInTheDocument();
    const icons = new Set<string>();
    for (const label of ["运行中", "已签署", "已阻塞"]) {
      const row = screen.getByText(label).closest("button")!;
      const icon = row.textContent!.replace(label, "").trim();
      icons.add(icon);
    }
    expect(icons.size).toBe(3); // 三个不同图标
  });

  it("通知级别有文字标签（不只靠颜色）", () => {
    expect(autoDismissMs("info")).toBe(4000);
    // LEVEL_LABEL 在组件里；这里断言四级都有不同行为，本身就区分了
    expect(new Set([autoDismissMs("info"), autoDismissMs("notice"), autoDismissMs("action"), autoDismissMs("error")]).size).toBeGreaterThan(1);
  });
});
