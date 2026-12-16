import {
  BASE_COMMANDS,
  filterCommands,
  fuzzyScore,
  groupCommands,
  moveIndex,
  stageCommands,
  type Command,
} from "./commandPalette";

const cmd = (over: Partial<Command> = {}): Command => ({
  id: "x", group: "action", title: "测试命令", ...over,
});

describe("命令清单覆盖", () => {
  it("覆盖四类命令（跳转/动作/设置/帮助）", () => {
    const groups = new Set(BASE_COMMANDS.map((c) => c.group));
    expect(groups).toEqual(new Set(["action", "setting", "help"]));
    // jump 由 stageCommands 生成
    expect(stageCommands([])).toEqual([]);
  });

  it("关键动作都有键盘入口（docs/05 I7）", () => {
    const ids = new Set(BASE_COMMANDS.map((c) => c.id));
    for (const need of [
      "action.runGate", "action.requestReview", "action.sign",
      "action.diagnose", "action.startMilestone", "action.revise",
      "action.recoverSession",
    ]) {
      expect(ids.has(need)).toBe(true);
    }
  });

  it("阶段跳转命令按阶段生成", () => {
    const cmds = stageCommands([
      { id: 1, name: "立项", status: "signed" },
      { id: 4, name: "数值设计", status: "running" },
    ]);
    expect(cmds).toHaveLength(2);
    expect(cmds[0]!.id).toBe("jump.stage.1");
    expect(cmds[1]!.title).toContain("数值设计");
    // keywords 里带状态，便于搜"running"
    expect(cmds[1]!.keywords).toContain("running");
  });
});

describe("模糊匹配", () => {
  it("完整子串匹配得分高", () => {
    const s = fuzzyScore("门禁", cmd({ title: "重跑门禁" }));
    expect(s).toBeGreaterThan(900);
  });

  it("英文关键词可匹配", () => {
    expect(fuzzyScore("gate", cmd({ title: "重跑门禁", keywords: "gate check" }))).toBeGreaterThan(0);
  });

  it("子序列匹配成功", () => {
    // "诊断" 在 "诊断当前阶段" 里连续出现
    expect(fuzzyScore("诊断", cmd({ title: "诊断当前阶段" }))).toBeGreaterThan(0);
  });

  it("完全不匹配返回 -1", () => {
    expect(fuzzyScore("zzzz", cmd({ title: "重跑门禁" }))).toBe(-1);
  });

  it("空查询返回 0", () => {
    expect(fuzzyScore("", cmd())).toBe(0);
  });
});

describe("过滤与排序", () => {
  it("空查询按分组顺序列（动作优先）", () => {
    const list = filterCommands(BASE_COMMANDS, "");
    expect(list[0]!.group).toBe("action");
  });

  it("有查询时按相关度排序", () => {
    const list = filterCommands(BASE_COMMANDS, "签署");
    expect(list.length).toBeGreaterThan(0);
    expect(list[0]!.title).toContain("签署");
  });

  it("过滤掉不匹配的", () => {
    const list = filterCommands(BASE_COMMANDS, "zzzzzz");
    expect(list).toEqual([]);
  });

  it("中文与英文都能搜到", () => {
    expect(filterCommands(BASE_COMMANDS, "诊断").length).toBeGreaterThan(0);
    expect(filterCommands(BASE_COMMANDS, "diagnose").length).toBeGreaterThan(0);
    expect(filterCommands(BASE_COMMANDS, "milestone").length).toBeGreaterThan(0);
  });
});

describe("分组渲染", () => {
  it("只包含非空分组，且顺序固定", () => {
    const groups = groupCommands([
      cmd({ id: "h", group: "help", title: "帮助" }),
      cmd({ id: "a", group: "action", title: "动作" }),
    ]);
    expect(groups.map((g) => g.group)).toEqual(["action", "help"]);
    expect(groups[0]!.label).toBe("动作");
  });
});

describe("键盘导航", () => {
  it("上下移动带循环", () => {
    expect(moveIndex(0, 1, 3)).toBe(1);
    expect(moveIndex(2, 1, 3)).toBe(0); // 到底回到顶
    expect(moveIndex(0, -1, 3)).toBe(2); // 顶往上到最后
  });

  it("空列表返回 0", () => {
    expect(moveIndex(0, 1, 0)).toBe(0);
  });
});
