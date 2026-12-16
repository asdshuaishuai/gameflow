import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { DiagnosisPanel, countBySeverity, sortFindings, type StageDiagnosis } from "./DiagnosisPanel";

const report: StageDiagnosis = {
  stage: 6,
  name: "人物设计",
  status: "reviewing",
  blocked: true,
  nextStep: "review/request 发起独立审查",
  findings: [
    { code: "vision.ok", severity: "info", summary: "1 个视觉检查项均已通过" },
    { code: "review.missing", severity: "blocker", summary: "还没有审查报告", nextAction: "review/request 发起独立审查" },
    { code: "stage.stale", severity: "warning", summary: "阶段被标记为陈旧", detail: "需要复核产出" },
  ],
};

describe("sortFindings", () => {
  it("blocker 优先，其次 warning、info", () => {
    const sorted = sortFindings(report.findings);
    expect(sorted.map((f) => f.severity)).toEqual(["blocker", "warning", "info"]);
  });

  it("同级按 code 稳定排序", () => {
    const sorted = sortFindings([
      { code: "b.z", severity: "blocker", summary: "z" },
      { code: "b.a", severity: "blocker", summary: "a" },
    ]);
    expect(sorted.map((f) => f.code)).toEqual(["b.a", "b.z"]);
  });
});

describe("countBySeverity", () => {
  it("按严重程度计数", () => {
    expect(countBySeverity(report.findings)).toEqual({ blocker: 1, warning: 1, info: 1 });
  });
});

describe("DiagnosisPanel", () => {
  it("展示阻塞状态与下一步", () => {
    render(<DiagnosisPanel report={report} />);
    expect(screen.getByText("阻塞中")).toBeInTheDocument();
    expect(screen.getByText(/下一步：/)).toBeInTheDocument();
    // nextStep 与建议里都会出现同一句话，用 getAllBy 更稳妥
    expect(screen.getAllByText(/review\/request 发起独立审查/).length).toBeGreaterThan(0);
  });

  it("列出全部发现并带可执行建议", () => {
    render(<DiagnosisPanel report={report} />);
    expect(screen.getAllByText("阻塞").length).toBeGreaterThan(0);
    expect(screen.getByText("还没有审查报告")).toBeInTheDocument();
    expect(screen.getByText(/→ review\/request/)).toBeInTheDocument();
    expect(screen.getByText("阶段被标记为陈旧")).toBeInTheDocument();
    expect(screen.getByText(/需要复核产出/)).toBeInTheDocument();
  });

  it("发现按严重程度排序渲染", () => {
    render(<DiagnosisPanel report={report} />);
    const items = screen.getAllByRole("listitem");
    expect(items[0]!.textContent).toContain("还没有审查报告");
  });

  it("不阻塞时显示可推进", () => {
    render(
      <DiagnosisPanel
        report={{ ...report, blocked: false, nextStep: undefined, findings: [] }}
      />,
    );
    expect(screen.getByText("可推进")).toBeInTheDocument();
    expect(screen.getByText(/没有问题，阶段可正常推进/)).toBeInTheDocument();
  });

  it("空状态提示点击诊断", () => {
    render(<DiagnosisPanel report={null} onRefresh={() => {}} />);
    expect(screen.getByText(/点击「诊断」/)).toBeInTheDocument();
  });

  it("点击诊断触发回调", async () => {
    const onRefresh = vi.fn();
    render(<DiagnosisPanel report={report} onRefresh={onRefresh} />);
    await userEvent.click(screen.getByRole("button", { name: "重新诊断" }));
    expect(onRefresh).toHaveBeenCalled();
  });

  it("loading 时禁用按钮", () => {
    render(<DiagnosisPanel report={null} loading onRefresh={() => {}} />);
    expect(screen.getByRole("button", { name: "诊断" })).toBeDisabled();
  });

  it("错误信息可见", () => {
    render(<DiagnosisPanel report={report} error="核心未连接" />);
    expect(screen.getByText("核心未连接")).toBeInTheDocument();
  });
});
