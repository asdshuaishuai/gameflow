import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { EvidenceCard, canSignChecks } from "./EvidenceCard";
import type { GateReport, ReviewReport, Stage } from "../bridge/protocol";

function stage(overrides: Partial<Stage> = {}): Stage {
  return {
    schemaVersion: 1,
    id: 1,
    name: "立项与选型",
    revision: 3,
    status: "signable",
    flags: { stale: false, paused: false, needsHuman: false },
    rounds: { production: 1, review: 1 },
    sessions: {},
    currentGate: { revision: 1, overall: "pass", path: "gameflow/gates/1/1.json" },
    currentReview: { round: 1, verdict: "pass", path: "gameflow/reviews/1/r1.json" },
    signoff: null,
    haltedReason: "",
    usage: { inputTokens: 0, outputTokens: 0, costUsd: null, runMs: 0 },
    updatedAt: "",
    ...overrides,
  };
}

const gate: GateReport = {
  schemaVersion: 1,
  stage: 1,
  revision: 1,
  gateRevision: 1,
  evaluatedAt: "2026-12-04T00:00:00Z",
  layers: {
    L0: {
      status: "pass",
      checks: [
        { checkId: "s1.pitch.exists", layer: 0, title: "pitch 文档存在", severity: "blocking", status: "pass", detail: "存在", durationMs: 0 },
        { checkId: "s1.pitch.length", layer: 0, title: "pitch ≥ 200 字", severity: "blocking", status: "pass", detail: "共 240 字符", durationMs: 0 },
      ],
    },
    L1: { status: "pass", checks: [] },
    L2: { status: "not_applicable", reason: "本阶段无该层检查项" },
    L3: { status: "pending" },
  },
  overall: "pass",
  blocking: [],
  warnings: [],
};

const review: ReviewReport = {
  schemaVersion: 1,
  revision: 1,
  stage: 1,
  round: 1,
  verdict: "pass",
  dimensions: { 完整性: { score: 3, notes: "" }, 一致性: { score: 2, notes: "" } },
  issues: [{ id: "C005", severity: "P1", title: "范围偏大", evidence: "", suggestion: "" }],
  summary: "可用",
  warnings: ["维度 一致性 得分偏低（2/3）", "P1 C005：范围偏大"],
};

function setup(props: Partial<React.ComponentProps<typeof EvidenceCard>> = {}) {
  const onSign = vi.fn();
  const onRunGate = vi.fn();
  render(
    <EvidenceCard
      stage={stage()}
      gate={gate}
      review={review}
      ledger={null}
      busy={false}
      onRunGate={onRunGate}
      onSign={onSign}
      {...props}
    />,
  );
  return { onSign, onRunGate };
}

describe("canSignChecks", () => {
  it("五条件与文档一一对应", () => {
    const checks = canSignChecks(stage(), gate, review);
    expect(checks).toHaveLength(5);
    expect(checks.every((c) => c.ok)).toBe(true);
  });

  it("stale 或门禁失败时条件不满足", () => {
    const staleChecks = canSignChecks(
      stage({ flags: { stale: true, paused: false, needsHuman: false } }),
      gate,
      review,
    );
    expect(staleChecks.find((c) => c.label.includes("stale"))!.ok).toBe(false);

    const failedGate = canSignChecks(stage(), { ...gate, overall: "fail" }, review);
    expect(failedGate.find((c) => c.label.includes("门禁"))!.ok).toBe(false);
  });
});

describe("EvidenceCard", () => {
  it("展示门禁分层与检查详情", () => {
    setup();
    expect(screen.getByText("L0 ✓")).toBeInTheDocument();
    expect(screen.getByText("L2 —")).toBeInTheDocument();
    expect(screen.getByText("pitch ≥ 200 字")).toBeInTheDocument();
    expect(screen.getByText("共 240 字符")).toBeInTheDocument();
  });

  it("展示审查维度与问题", () => {
    setup();
    expect(screen.getByText("PASS")).toBeInTheDocument();
    expect(screen.getByText("范围偏大")).toBeInTheDocument();
    expect(screen.getByText("一致性")).toBeInTheDocument();
  });

  it("警告未全部确认时签署按钮不可用", async () => {
    const { onSign } = setup();
    const signBtn = screen.getByRole("button", { name: "签署" });
    expect(signBtn).toBeDisabled();

    const boxes = screen.getAllByRole("checkbox");
    expect(boxes).toHaveLength(2);
    await userEvent.click(boxes[0]!);
    expect(signBtn).toBeDisabled(); // 还差一条
    await userEvent.click(boxes[1]!);
    expect(signBtn).toBeEnabled();

    await userEvent.click(signBtn);
    expect(onSign).toHaveBeenCalledWith(review.warnings);
  });

  it("无警告时满足条件即可签署", async () => {
    const { onSign } = setup({ review: { ...review, warnings: [] } });
    const signBtn = screen.getByRole("button", { name: "签署" });
    expect(signBtn).toBeEnabled();
    await userEvent.click(signBtn);
    expect(onSign).toHaveBeenCalled();
  });

  it("条件不满足时签署禁用并说明原因", () => {
    setup({ stage: stage({ status: "running" }) });
    const signBtn = screen.getByRole("button", { name: "签署" });
    expect(signBtn).toBeDisabled();
    expect(signBtn).toHaveAttribute("title", "条件未满足，不能签署");
  });

  it("已签署时展示绑定信息，不再显示签署按钮可用态", () => {
    setup({
      stage: stage({
        status: "signed",
        signoff: { signedAt: "", gateRevision: 1, baselineHash: "sha256:abcdef0123456789" },
      }),
    });
    expect(screen.getByText(/已签署 · gateRevision 1/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "签署" })).toBeDisabled();
  });

  it("运行门禁按钮触发回调", async () => {
    const { onRunGate } = setup();
    await userEvent.click(screen.getByRole("button", { name: "运行门禁" }));
    expect(onRunGate).toHaveBeenCalled();
  });

  it("没有门禁报告时给出提示", () => {
    setup({ gate: null });
    expect(screen.getByText(/尚未运行门禁/)).toBeInTheDocument();
  });
});

describe("带意见让 agent 修改", () => {
  it("审查有问题时提供内联意见输入与修改按钮", async () => {
    const onRevise = vi.fn();
    render(
      <EvidenceCard
        stage={stage()}
        gate={gate}
        review={review}
        ledger={null}
        busy={false}
        onRunGate={() => {}}
        onSign={() => {}}
        onRevise={onRevise}
      />,
    );

    const input = screen.getByLabelText("修改意见");
    await userEvent.type(input, "把美术规格统一");
    await userEvent.click(screen.getByRole("button", { name: /按这些意见让 agent 修改/ }));
    expect(onRevise).toHaveBeenCalledWith("把美术规格统一");
    expect((input as HTMLTextAreaElement).value).toBe("");
  });

  it("意见可留空（只回灌审查问题）", async () => {
    const onRevise = vi.fn();
    render(
      <EvidenceCard
        stage={stage()}
        gate={gate}
        review={review}
        ledger={null}
        busy={false}
        onRunGate={() => {}}
        onSign={() => {}}
        onRevise={onRevise}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /按这些意见让 agent 修改/ }));
    expect(onRevise).toHaveBeenCalledWith("");
  });

  it("未提供 onRevise 时不显示修改入口", () => {
    render(
      <EvidenceCard
        stage={stage()}
        gate={gate}
        review={review}
        ledger={null}
        busy={false}
        onRunGate={() => {}}
        onSign={() => {}}
      />,
    );
    expect(screen.queryByRole("button", { name: /按这些意见让 agent 修改/ })).toBeNull();
  });

  it("signable 时底部出现「带意见修改」", () => {
    const onRevise = vi.fn();
    render(
      <EvidenceCard
        stage={stage()}
        gate={gate}
        review={review}
        ledger={null}
        busy={false}
        onRunGate={() => {}}
        onSign={() => {}}
        onRevise={onRevise}
      />,
    );
    expect(screen.getByRole("button", { name: "带意见修改" })).toBeEnabled();
  });

  it("needsHuman 的 halted 阶段也能带意见修改", () => {
    render(
      <EvidenceCard
        stage={stage({
          status: "halted",
          flags: { stale: false, paused: false, needsHuman: true },
        })}
        gate={gate}
        review={review}
        ledger={null}
        busy={false}
        onRunGate={() => {}}
        onSign={() => {}}
        onRevise={() => {}}
      />,
    );
    expect(screen.getByRole("button", { name: "带意见修改" })).toBeEnabled();
  });
});

describe("agent 请求签署", () => {
  it("展示请求摘要与门禁版本，并提示签署仍是人的动作", () => {
    render(
      <EvidenceCard
        stage={stage()}
        gate={gate}
        review={review}
        ledger={{
          records: [],
          effective: false,
          signoffRequest: {
            stage: 1,
            at: "2026-12-04T02:00:00Z",
            by: "agent",
            summary: "产出已就绪，请审阅",
            gateRevision: 3,
          },
        }}
        busy={false}
        onRunGate={() => {}}
        onSign={() => {}}
      />,
    );
    expect(screen.getByText("agent 请求签署")).toBeInTheDocument();
    expect(screen.getByText(/产出已就绪，请审阅/)).toBeInTheDocument();
    expect(screen.getByText(/基于 gateRevision 3/)).toBeInTheDocument();
    expect(screen.getByText(/签署仍是你的动作/)).toBeInTheDocument();
  });

  it("没有请求时不渲染该区块", () => {
    render(
      <EvidenceCard
        stage={stage()}
        gate={gate}
        review={review}
        ledger={{ records: [], effective: false }}
        busy={false}
        onRunGate={() => {}}
        onSign={() => {}}
      />,
    );
    expect(screen.queryByText("agent 请求签署")).toBeNull();
  });

  it("请求不改变签署按钮的可用条件（仍需 canSign 全满足）", () => {
    render(
      <EvidenceCard
        stage={stage({ status: "running" })}
        gate={gate}
        review={review}
        ledger={{
          records: [],
          effective: false,
          signoffRequest: { stage: 1, at: "", by: "agent", gateRevision: 1 },
        }}
        busy={false}
        onRunGate={() => {}}
        onSign={() => {}}
      />,
    );
    expect(screen.getByRole("button", { name: "签署" })).toBeDisabled();
  });
});
