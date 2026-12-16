import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  ParallelBanner,
  lastLineOf,
  pickParallelStages,
  unreadCounts,
  type RunningStageCard,
} from "./ParallelBanner";
import type { Stage } from "../bridge/protocol";
import type { ConvItem } from "./conversation";

function stage(id: number, status: Stage["status"], name = ""): Stage {
  return {
    schemaVersion: 1,
    id,
    name: name || `阶段${id}`,
    revision: 1,
    status,
    flags: { stale: false, paused: false, needsHuman: false },
    rounds: { production: 0, review: 0 },
    sessions: {},
    currentGate: null,
    currentReview: null,
    signoff: null,
    haltedReason: "",
    usage: { inputTokens: 0, outputTokens: 0, costUsd: null, runMs: 0 },
    updatedAt: "",
  };
}

describe("pickParallelStages", () => {
  it("挑出除当前外仍在运行或审查中的阶段", () => {
    const stages = [
      stage(1, "signed"),
      stage(4, "running"),
      stage(6, "reviewing"),
      stage(7, "idle"),
    ];
    const got = pickParallelStages(stages, 4).map((s) => s.id);
    expect(got).toEqual([6]); // 4 是当前，其余 signed/idle 不算
  });

  it("没有并行阶段时返回空", () => {
    expect(pickParallelStages([stage(1, "signed")], 1)).toEqual([]);
  });

  it("结果按阶段号排序", () => {
    const stages = [stage(9, "running"), stage(4, "running"), stage(6, "running")];
    expect(pickParallelStages(stages, 1).map((s) => s.id)).toEqual([4, 6, 9]);
  });
});

describe("lastLineOf", () => {
  it("优先取最后一条消息", () => {
    const items: ConvItem[] = [
      { kind: "message", text: "第一句" },
      { kind: "tool", title: "读文件", status: "completed" },
      { kind: "message", text: "正在生成数值表" },
    ];
    expect(lastLineOf(items)).toBe("正在生成数值表");
  });

  it("没有消息时退回工具/思考", () => {
    expect(lastLineOf([{ kind: "tool", title: "读文件", status: "" }])).toContain("读文件");
    expect(lastLineOf([{ kind: "thought", text: "先看看文档" }])).toContain("先看看文档");
  });

  it("空列表返回空串", () => {
    expect(lastLineOf(undefined)).toBe("");
    expect(lastLineOf([])).toBe("");
  });

  it("长文本截断", () => {
    const long = "很长的内容".repeat(20);
    const out = lastLineOf([{ kind: "message", text: long }], 10);
    expect(out.length).toBeLessThanOrEqual(11); // 10 + 省略号
    expect(out.endsWith("…")).toBe(true);
  });
});

describe("unreadCounts", () => {
  it("计算除当前阶段外的增量", () => {
    const totals = { 1: 5, 4: 12, 6: 3 };
    const seen = { 1: 5, 4: 2, 6: 3 };
    expect(unreadCounts(totals, seen, 1)).toEqual({ 4: 10, 6: 0 });
  });

  it("没有快照时全部算未读", () => {
    expect(unreadCounts({ 4: 7 }, {}, 1)).toEqual({ 4: 7 });
  });

  it("不会出现负数", () => {
    expect(unreadCounts({ 4: 1 }, { 4: 9 }, 1)).toEqual({ 4: 0 });
  });
});

describe("ParallelBanner", () => {
  const others: RunningStageCard[] = [
    { stage: stage(6, "running", "人物设计"), lastLine: "正在生成角色表", unread: 12 },
    { stage: stage(9, "reviewing", "骨架搭建"), lastLine: "", unread: 0 },
  ];

  it("展示其他运行中的阶段、状态与未读角标", () => {
    render(<ParallelBanner others={others} onSelect={() => {}} />);
    expect(screen.getByText("并行中")).toBeInTheDocument();
    expect(screen.getByText(/人物设计/)).toBeInTheDocument();
    expect(screen.getByText("12")).toBeInTheDocument();
    expect(screen.getByText("运行中")).toBeInTheDocument();
    expect(screen.getByText("审查中")).toBeInTheDocument();
  });

  it("点击切换阶段", async () => {
    const onSelect = vi.fn();
    render(<ParallelBanner others={others} onSelect={onSelect} />);
    await userEvent.click(screen.getByText(/人物设计/));
    expect(onSelect).toHaveBeenCalledWith(6);
  });

  it("没有并行阶段时不渲染", () => {
    const { container } = render(<ParallelBanner others={[]} onSelect={() => {}} />);
    expect(container.firstChild).toBeNull();
  });

  it("未读为 0 时不显示角标", () => {
    render(<ParallelBanner others={[others[1]!]} onSelect={() => {}} />);
    expect(screen.queryByText("0")).toBeNull();
  });

  it("无内容时用状态文案做提示", () => {
    render(<ParallelBanner others={[others[1]!]} onSelect={() => {}} />);
    expect(screen.getByTitle("审查中")).toBeInTheDocument();
  });
});
