import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MilestoneRunner, planStages, parallelPeer } from "./MilestoneRunner";
import type { Stage } from "../bridge/protocol";

function stage(id: number, status: Stage["status"]): Stage {
  return {
    schemaVersion: 1, id, name: `阶段${id}`, revision: 1, status,
    flags: { stale: false, paused: false, needsHuman: false },
    rounds: { production: 0, review: 0 }, sessions: {},
    currentGate: null, currentReview: null, signoff: null,
    haltedReason: "", usage: { inputTokens: 0, outputTokens: 0, costUsd: null, runMs: 0 },
    updatedAt: "",
  };
}

describe("planStages（运行范围推导）", () => {
  it("只列出目标之前尚未签署的阶段", () => {
    const stages = [stage(1, "signed"), stage(2, "signed"), stage(3, "idle"), stage(4, "idle")];
    expect(planStages(stages, 4)).toEqual([3, 4]);
  });

  it("全部已签署时为空", () => {
    const stages = [stage(1, "signed"), stage(2, "signed")];
    expect(planStages(stages, 2)).toEqual([]);
  });
});

describe("parallelPeer（并行同伴）", () => {
  it("4 与 6 同组且无依赖 → 互为同伴", () => {
    expect(parallelPeer([4, 6], 4)).toBe(6);
    expect(parallelPeer([4, 6], 6)).toBe(4);
  });

  it("7 与 8 有硬依赖 → 不算并行", () => {
    expect(parallelPeer([7, 8], 7)).toBeNull();
  });

  it("不在同一组 → null", () => {
    expect(parallelPeer([3, 5], 3)).toBeNull();
  });
});

describe("MilestoneRunner", () => {
  const stages = [stage(1, "signed"), stage(2, "signed"), stage(3, "idle"), stage(4, "idle")];
  const base = {
    open: true, stages, defaultTarget: 4, usage: null,
    busy: false, onClose: () => {}, onRun: () => {},
  };

  it("列出将执行的阶段与停下条件", () => {
    render(<MilestoneRunner {...base} />);
    expect(screen.getByText(/运行到阶段 4/)).toBeInTheDocument();
    // 计划含 3(玩法设计) 与 4(数值设计)——用协议里的阶段名断言
    expect(screen.getAllByText("玩法设计").length).toBeGreaterThan(0);
    expect(screen.getAllByText("数值设计").length).toBeGreaterThan(0);
    expect(screen.getByText(/停下等你/)).toBeInTheDocument();
  });

  it("无历史用量时提示建议设上限", () => {
    render(<MilestoneRunner {...base} />);
    expect(screen.getByText(/无法预估/)).toBeInTheDocument();
  });

  it("开始运行回调带目标与费用上限", async () => {
    const onRun = vi.fn();
    render(<MilestoneRunner {...base} onRun={onRun} />);
    await userEvent.click(screen.getByText("开始运行"));
    expect(onRun).toHaveBeenCalledWith({ targetStage: 4, maxCostUsd: undefined });
  });

  it("计划为空时开始按钮禁用", () => {
    render(<MilestoneRunner {...base} stages={[stage(1, "signed")]} defaultTarget={1} />);
    expect(screen.getByText("开始运行")).toBeDisabled();
  });

  it("open=false 不渲染", () => {
    const { container } = render(<MilestoneRunner {...base} open={false} />);
    expect(container.firstChild).toBeNull();
  });
});
