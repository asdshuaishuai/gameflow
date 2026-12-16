import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StageNav, deriveStageRows } from "./StageNav";
import type { Stage } from "../bridge/protocol";

function stage(id: number, overrides: Partial<Stage> = {}): Stage {
  return {
    schemaVersion: 1,
    id,
    name: "",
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

describe("deriveStageRows", () => {
  it("依赖未签署时标记锁定并给出原因", () => {
    const rows = deriveStageRows([stage(1, { status: "signed" }), stage(2, { status: "idle" })]);
    const row3 = rows.find((r) => r.id === 3)!;
    expect(row3.locked).toBe(true);
    expect(row3.lockReason).toContain("阶段 2");

    const row2 = rows.find((r) => r.id === 2)!;
    expect(row2.locked).toBe(false); // 依赖 1 已签署
  });

  it("阶段 9 需要 5 与 8 都签署", () => {
    const rows = deriveStageRows([
      stage(1, { status: "signed" }),
      stage(2, { status: "signed" }),
      stage(3, { status: "signed" }),
      stage(4, { status: "signed" }),
      stage(5, { status: "signed" }),
      stage(6, { status: "signed" }),
      stage(7, { status: "signed" }),
      stage(8, { status: "idle" }),
    ]);
    const row9 = rows.find((r) => r.id === 9)!;
    expect(row9.locked).toBe(true);
    expect(row9.lockReason).toContain("阶段 8");
    expect(row9.lockReason).not.toContain("阶段 5");
  });

  it("标记与暂停状态被带出", () => {
    const rows = deriveStageRows([
      stage(1, { status: "signable", flags: { stale: true, paused: false, needsHuman: false } }),
      stage(2, { status: "running", flags: { stale: false, paused: true, needsHuman: true } }),
    ]);
    expect(rows[0]!.stale).toBe(true);
    expect(rows[1]!.paused).toBe(true);
    expect(rows[1]!.needsHuman).toBe(true);
  });

  it("缺文档的阶段按 idle 展示并使用内置名称", () => {
    const rows = deriveStageRows([]);
    expect(rows).toHaveLength(10);
    expect(rows[0]!.status).toBe("idle");
    expect(rows[0]!.name).toBe("立项与选型");
  });
});

describe("StageNav", () => {
  it("按里程碑分组并显示进度", () => {
    render(
      <StageNav
        stages={[stage(1, { status: "signed", name: "立项与选型" }), stage(2, { status: "signed", name: "剧情" })]}
        selected={3}
        onSelect={() => {}}
      />,
    );
    expect(screen.getByText("M0")).toBeInTheDocument();
    expect(screen.getByText("2/2")).toBeInTheDocument();
    expect(screen.getByText("立项与选型")).toBeInTheDocument();
  });

  it("状态用图标 + 文字三重编码", () => {
    render(
      <StageNav
        stages={[stage(1, { status: "signed" }), stage(2, { status: "reviewing" })]}
        selected={1}
        onSelect={() => {}}
      />,
    );
    // 已签署：✓ 图标与"已签署"文字同时存在
    const signedRow = screen.getByText("已签署").closest("button")!;
    expect(signedRow.textContent).toContain("✓");
    const reviewingRow = screen.getByText("审查中").closest("button")!;
    expect(reviewingRow.textContent).toContain("◎");
    expect(reviewingRow.getAttribute("data-tone")).toBe("purple");
  });

  it("点击阶段回调 id", async () => {
    const onSelect = vi.fn();
    render(<StageNav stages={[]} selected={1} onSelect={onSelect} />);
    await userEvent.click(screen.getByText("剧情与世界观"));
    expect(onSelect).toHaveBeenCalledWith(2);
  });

  it("stale 与 needsHuman 各自显示角标", () => {
    render(
      <StageNav
        stages={[
          stage(1, { status: "signable", flags: { stale: true, paused: false, needsHuman: false } }),
          stage(2, { status: "halted", flags: { stale: false, paused: false, needsHuman: true } }),
        ]}
        selected={1}
        onSelect={() => {}}
      />,
    );
    expect(screen.getByTitle("上游已变更").textContent).toContain("⟳");
    expect(screen.getByTitle("需要人工裁决").textContent).toContain("⚠");
  });
});

describe("并行可见性", () => {
  it("多个阶段同时 running 时全部显示为运行中", () => {
    render(
      <StageNav
        stages={[stage(4, { status: "running" }), stage(6, { status: "running" })]}
        selected={4}
        onSelect={() => {}}
      />,
    );
    // 两行都应是"运行中"文字 + ● 图标
    const running = screen.getAllByText("运行中");
    expect(running).toHaveLength(2);
    for (const el of running) {
      expect(el.closest("button")!.textContent).toContain("●");
    }
  });

  it("当前阶段有 aria-current，其他运行中阶段没有", () => {
    render(
      <StageNav
        stages={[stage(4, { status: "running" }), stage(6, { status: "running" })]}
        selected={4}
        onSelect={() => {}}
      />,
    );
    const rows = screen.getAllByText("运行中").map((el) => el.closest("button")!);
    expect(rows[0]!.getAttribute("aria-current")).toBe("step");
    expect(rows[1]!.getAttribute("aria-current")).toBeNull();
  });

  it("运行中与审查中并存时各自有正确的色调", () => {
    render(
      <StageNav
        stages={[stage(4, { status: "running" }), stage(6, { status: "reviewing" })]}
        selected={1}
        onSelect={() => {}}
      />,
    );
    const running = screen.getByText("运行中").closest("button")!;
    const reviewing = screen.getByText("审查中").closest("button")!;
    expect(running.getAttribute("data-tone")).toBe("blue");
    expect(reviewing.getAttribute("data-tone")).toBe("purple");
  });
});

describe("未读与需处理（docs/05 §4.1 / V5）", () => {
  it("未读计数以角标显示", () => {
    render(
      <StageNav stages={[stage(1), stage(2)]} selected={2} unread={{ 1: 5, 2: 3 }} onSelect={() => {}} />,
    );
    // 组件按传入的 unread 直接渲染；"排除当前阶段"由上层 unreadCounts 负责。
    expect(screen.getByLabelText("5 条未读")).toBeInTheDocument();
    expect(screen.getByLabelText("3 条未读")).toBeInTheDocument();
  });

  it("超大未读显示 99+", () => {
    render(
      <StageNav stages={[stage(2)]} selected={1} unread={{ 2: 150 }} onSelect={() => {}} />,
    );
    expect(screen.getByLabelText("150 条未读").textContent).toBe("99+");
  });

  it("需处理的阶段带 attention 标记（琥珀色语义）", () => {
    render(
      <StageNav
        stages={[stage(1, { status: "signable" }), stage(2)]}
        selected={1}
        needsAttention={new Set([1])}
        onSelect={() => {}}
      />,
    );
    const row = screen.getByText("待签署").closest("button")!;
    expect(row.getAttribute("data-attention")).toBe("true");
    expect(row.className).toContain("stagenav__row--attention");
  });

  it("未提供的 unread / needsAttention 不报错（向后兼容）", () => {
    render(<StageNav stages={[stage(1)]} selected={1} onSelect={() => {}} />);
    // 阶段 1 行内状态文字存在（首行）
    expect(screen.getAllByText("待开始").length).toBeGreaterThan(0);
  });
});
