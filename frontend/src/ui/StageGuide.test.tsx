import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StageGuide, deriveGuide } from "./StageGuide";
import type { Stage } from "../bridge/protocol";

function stage(id: number, overrides: Partial<Stage> = {}): Stage {
  return {
    schemaVersion: 1,
    id,
    name: `阶段${id}`,
    revision: 1,
    status: "idle",
    flags: { stale: false, paused: false, needsHuman: false },
    rounds: { production: 0, review: 0 },
    sessions: {},
    currentGate: null,
    currentReview: null,
    signoff: null,
    haltedReason: "",
    usage: { inputTokens: 0, outputTokens: 0, costUsd: null, runMs: 0 },
    updatedAt: "",
    ...overrides,
  };
}

describe("deriveGuide", () => {
  it("给出阶段目标与产出清单", () => {
    const g = deriveGuide(stage(4, { name: "数值设计" }));
    expect(g.name).toBe("数值设计");
    expect(g.goal).toContain("数值");
    expect(g.outputs.some((o) => o.includes("属性表"))).toBe(true);
  });

  it("未知阶段回退到通用描述且不崩", () => {
    const g = deriveGuide(stage(99));
    expect(g.goal).toContain("检查项");
    expect(g.outputs).toEqual([]);
  });
});

describe("StageGuide", () => {
  const base = {
    stage: stage(3, { name: "玩法设计" }),
    ready: true,
    checkCount: 3,
    busy: false,
    connected: true,
    onStart: () => {},
    onDiscuss: () => {},
  };

  it("展示目标、产出与检查数量", () => {
    render(<StageGuide {...base} />);
    expect(screen.getByText("玩法设计")).toBeInTheDocument();
    expect(screen.getByText("03_GDD.md")).toBeInTheDocument();
    expect(screen.getByText(/3 项门禁检查/)).toBeInTheDocument();
  });

  it("上游未就绪时显示等待提示", () => {
    render(<StageGuide {...base} ready={false} readyHint="等待 阶段 2 签署" />);
    expect(screen.getByText("等待 阶段 2 签署")).toBeInTheDocument();
  });

  it("开始与讨论按钮各自回调", async () => {
    const onStart = vi.fn();
    const onDiscuss = vi.fn();
    render(<StageGuide {...base} onStart={onStart} onDiscuss={onDiscuss} />);
    await userEvent.click(screen.getByText(/开始此阶段/));
    expect(onStart).toHaveBeenCalled();
    await userEvent.click(screen.getByText(/先和 agent 讨论/));
    expect(onDiscuss).toHaveBeenCalled();
  });

  it("未连接核心时按钮禁用并提示", () => {
    render(<StageGuide {...base} connected={false} />);
    const start = screen.getByText(/开始此阶段/).closest("button")!;
    expect(start).toBeDisabled();
    expect(screen.getByText(/核心未连接/)).toBeInTheDocument();
  });
});
