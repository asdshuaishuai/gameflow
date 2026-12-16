import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { UsagePanel, activeStages, fmtCost, fmtTokens } from "./UsagePanel";
import type { UsageSummary } from "../bridge/protocol";

const summary: UsageSummary = {
  stages: [
    { stage: 1, name: "立项", inputTokens: 1200, outputTokens: 340, costUsd: 0.25, runMs: 0 },
    { stage: 4, name: "数值", inputTokens: 800, outputTokens: 60, costUsd: 0.1, runMs: 0 },
    { stage: 6, name: "人物", inputTokens: 0, outputTokens: 0, costUsd: null, runMs: 0 },
  ],
  total: { inputTokens: 2000, outputTokens: 400, costUsd: 0.35 },
};

describe("格式化", () => {
  it("token 千分位，0 显示破折号", () => {
    expect(fmtTokens(1200)).toBe("1,200");
    expect(fmtTokens(0)).toBe("—");
  });

  it("费用 null 显示破折号（不冒充 $0.00）", () => {
    expect(fmtCost(null)).toBe("—");
    expect(fmtCost(undefined)).toBe("—");
    expect(fmtCost(0)).toBe("$0");
    expect(fmtCost(0.0042)).toBe("$0.0042");
    expect(fmtCost(0.35)).toBe("$0.35");
  });
});

describe("activeStages", () => {
  it("只保留有用量的阶段", () => {
    const got = activeStages(summary.stages).map((s) => s.stage);
    expect(got).toEqual([1, 4]);
  });
});

describe("UsagePanel", () => {
  it("展示按阶段用量与合计", () => {
    render(<UsagePanel summary={summary} loading={false} onRefresh={() => {}} />);
    expect(screen.getByText(/1 立项/)).toBeInTheDocument();
    expect(screen.getByText("1,200")).toBeInTheDocument();
    expect(screen.getByText("合计")).toBeInTheDocument();
    expect(screen.getByText("2,000")).toBeInTheDocument();
    expect(screen.getByText("$0.35")).toBeInTheDocument();
  });

  it("没有数据的阶段不显示为一行 0", () => {
    render(<UsagePanel summary={summary} loading={false} onRefresh={() => {}} />);
    expect(screen.queryByText(/6 人物/)).toBeNull();
  });

  it("未连接/无数据时给出说明", () => {
    render(<UsagePanel summary={null} loading={false} onRefresh={() => {}} />);
    expect(screen.getByText(/还没有用量数据/)).toBeInTheDocument();
  });

  it("agent 未上报用量时明确说明而不是显示 0", () => {
    render(
      <UsagePanel
        summary={{ stages: [], total: { inputTokens: 0, outputTokens: 0, costUsd: null } }}
        loading={false}
        onRefresh={() => {}}
      />,
    );
    expect(screen.getByText(/尚未上报用量/)).toBeInTheDocument();
  });

  it("刷新按钮触发回调并在 loading 时禁用", async () => {
    const onRefresh = vi.fn();
    const { rerender } = render(<UsagePanel summary={summary} loading={false} onRefresh={onRefresh} />);
    await userEvent.click(screen.getByRole("button", { name: "刷新" }));
    expect(onRefresh).toHaveBeenCalled();

    rerender(<UsagePanel summary={summary} loading onRefresh={onRefresh} />);
    expect(screen.getByRole("button", { name: "刷新中…" })).toBeDisabled();
  });

  it("错误信息可见", () => {
    render(<UsagePanel summary={summary} loading={false} error="核心未连接" onRefresh={() => {}} />);
    expect(screen.getByText("核心未连接")).toBeInTheDocument();
  });
});
