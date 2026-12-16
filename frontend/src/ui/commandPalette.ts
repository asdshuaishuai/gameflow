/**
 * 命令面板（docs/05 §8：`Ctrl+K` 覆盖全部命令）。
 *
 * 目标：**所有高频操作都有键盘路径**（I7 键盘优先）。
 * 覆盖四类：跳转（阶段/文件/资源/画板）、动作、设置、帮助。
 *
 * 这里是纯逻辑：命令清单、模糊匹配、排序。组件只负责渲染与键盘事件。
 */

export type CommandGroup = "jump" | "action" | "setting" | "help";

export interface Command {
  id: string;
  group: CommandGroup;
  title: string;
  /** 搜索时额外匹配的关键词（英文名、拼音首字母等）。 */
  keywords?: string;
  /** 快捷键提示（仅展示，绑定在别处）。 */
  shortcut?: string;
  /** 需要参数的命令会在执行时提示（如"跳到阶段…"）。 */
  needsArgs?: boolean;
}

export const GROUP_LABEL: Record<CommandGroup, string> = {
  jump: "跳转",
  action: "动作",
  setting: "设置",
  help: "帮助",
};

/** 内置命令清单（10 阶段跳转在 buildCommands 里按项目状态生成）。 */
export const BASE_COMMANDS: Command[] = [
  // 动作
  { id: "action.startMilestone", group: "action", title: "运行到里程碑…", keywords: "run milestone 推进", needsArgs: true },
  { id: "action.diagnose", group: "action", title: "诊断当前阶段", keywords: "diagnose why stuck 卡住" },
  { id: "action.runGate", group: "action", title: "重跑门禁", keywords: "gate check 检查" },
  { id: "action.requestReview", group: "action", title: "发起审查", keywords: "review 审查" },
  { id: "action.sign", group: "action", title: "签署当前阶段", keywords: "sign signoff 签字" },
  { id: "action.revise", group: "action", title: "带意见让 agent 修改", keywords: "revise 返工 修改" },
  { id: "action.visionSubmit", group: "action", title: "人工提交视觉评分卡", keywords: "vision l2 评分" },
  { id: "action.recoverSession", group: "action", title: "恢复会话（断线续接）", keywords: "resume recover 重连" },
  { id: "action.scaffoldEngine", group: "action", title: "脚手架引擎工程…", keywords: "engine phaser scaffold" },
  { id: "action.buildEngine", group: "action", title: "构建引擎工程", keywords: "build engine 构建" },
  // 设置
  { id: "setting.connectAgent", group: "setting", title: "连接 agent…", keywords: "connect agent 连接" },
  { id: "setting.permissionPolicy", group: "setting", title: "切换权限策略", keywords: "permission policy 权限" },
  { id: "setting.usage", group: "setting", title: "查看用量与成本", keywords: "usage cost token 费用" },
  // 帮助
  { id: "help.shortcuts", group: "help", title: "快捷键速查", shortcut: "?", keywords: "shortcut keyboard 快捷键" },
  { id: "help.notifications", group: "help", title: "打开通知中心", keywords: "notification 通知" },
];

/** 生成阶段跳转命令。 */
export function stageCommands(
  stages: { id: number; name: string; status: string }[],
): Command[] {
  return stages.map((s) => ({
    id: `jump.stage.${s.id}`,
    group: "jump" as const,
    title: `跳到阶段 ${s.id} ${s.name}`,
    keywords: `stage ${s.id} ${s.status}`,
  }));
}

/** 打一个简单的模糊分：子序列匹配 + 前缀加成。返回 -1 表示不匹配。 */
export function fuzzyScore(query: string, cmd: Command): number {
  const q = query.trim().toLowerCase();
  if (q === "") return 0;
  const hay = (cmd.title + " " + (cmd.keywords ?? "")).toLowerCase();
  if (hay.includes(q)) {
    // 完整子串：位置越靠前分越高
    return 1000 - hay.indexOf(q);
  }
  // 子序列匹配（"yj" 匹配 "运行到里程碑"的拼音场景留给 keywords）
  let hi = 0;
  let score = 0;
  let lastMatch = -1;
  for (const ch of q) {
    const idx = hay.indexOf(ch, hi);
    if (idx < 0) return -1;
    // 连续匹配加分
    if (idx === lastMatch + 1) score += 2;
    else score += 1;
    lastMatch = idx;
    hi = idx + 1;
  }
  return score;
}

/** 过滤并排序命令。空查询时按分组顺序全列。 */
export function filterCommands(commands: Command[], query: string): Command[] {
  const q = query.trim();
  if (q === "") {
    const order: Record<CommandGroup, number> = { action: 0, jump: 1, setting: 2, help: 3 };
    return [...commands].sort((a, b) => {
      if (order[a.group] !== order[b.group]) return order[a.group] - order[b.group];
      return a.title.localeCompare(b.title);
    });
  }
  return commands
    .map((c) => ({ c, s: fuzzyScore(q, c) }))
    .filter((x) => x.s >= 0)
    .sort((a, b) => b.s - a.s || a.c.title.localeCompare(b.c.title))
    .map((x) => x.c);
}

/** 按分组归类（用于渲染分组标题）。 */
export function groupCommands(commands: Command[]): { group: CommandGroup; label: string; items: Command[] }[] {
  const order: CommandGroup[] = ["action", "jump", "setting", "help"];
  return order
    .map((g) => ({
      group: g,
      label: GROUP_LABEL[g],
      items: commands.filter((c) => c.group === g),
    }))
    .filter((g) => g.items.length > 0);
}

/** 键盘导航：在结果列表中移动高亮索引（带循环）。 */
export function moveIndex(current: number, delta: number, total: number): number {
  if (total <= 0) return 0;
  const next = current + delta;
  if (next < 0) return total - 1;
  if (next >= total) return 0;
  return next;
}
