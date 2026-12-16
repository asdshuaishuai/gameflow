import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { DEFAULT_DIMENSIONS, VisionFallback, previewVerdict } from "./VisionFallback";

const checks = [
  { checkId: "s6.silhouette", title: "剪影可区分", paths: ["context/06_剪影图.png"] },
  { checkId: "s5.flow.readable", title: "流程图可读", paths: ["context/05_流程图.png"] },
];

describe("previewVerdict（与引擎规则一致）", () => {
  it("全 2-3 分且无 P0 → pass", () => {
    expect(previewVerdict({ a: 3, b: 2 }, [])).toBe("pass");
  });

  it("任一维度 ≤1 → fail", () => {
    expect(previewVerdict({ a: 3, b: 1 }, [])).toBe("fail");
    expect(previewVerdict({ a: 0 }, [])).toBe("fail");
  });

  it("存在 P0 → fail（即使分数全满）", () => {
    expect(previewVerdict({ a: 3, b: 3 }, [{ severity: "P0" }])).toBe("fail");
  });

  it("P1/P2 不影响判定", () => {
    expect(previewVerdict({ a: 3 }, [{ severity: "P1" }, { severity: "P2" }])).toBe("pass");
  });
});

describe("VisionFallback", () => {
  it("展示检查项与证据路径", () => {
    render(<VisionFallback checks={checks} onSubmit={() => {}} />);
    expect(screen.getByText("人工视觉评分")).toBeInTheDocument();
    expect(screen.getByText("context/06_剪影图.png")).toBeInTheDocument();
  });

  it("单检查项时不显示下拉", () => {
    render(<VisionFallback checks={[checks[0]!]} onSubmit={() => {}} />);
    expect(screen.queryByLabelText("选择检查项")).toBeNull();
  });

  it("多检查项可切换", async () => {
    render(<VisionFallback checks={checks} onSubmit={() => {}} />);
    await userEvent.selectOptions(screen.getByLabelText("选择检查项"), "s5.flow.readable");
    expect(screen.getByText("context/05_流程图.png")).toBeInTheDocument();
  });

  it("提交时回传 checkId、维度分与异常", async () => {
    const onSubmit = vi.fn();
    render(<VisionFallback checks={checks} onSubmit={onSubmit} />);
    await userEvent.selectOptions(screen.getByLabelText("完整性"), "2");
    await userEvent.type(screen.getByLabelText("问题描述"), "文字偏小");
    await userEvent.click(screen.getByRole("button", { name: "提交评分卡" }));
    expect(onSubmit).toHaveBeenCalledWith(
      "s6.silhouette",
      expect.objectContaining({ 完整性: 2, 可读性: 3 }),
      [{ region: "整体", description: "文字偏小", severity: "P2" }],
    );
  });

  it("勾选 P0 时异常带 P0 且预览为不通过", async () => {
    const onSubmit = vi.fn();
    render(<VisionFallback checks={checks} onSubmit={onSubmit} />);
    expect(screen.getByText(/引擎判定：通过/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("checkbox"));
    expect(screen.getByText(/引擎判定：不通过/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "提交评分卡" }));
    expect(onSubmit.mock.calls[0]![2][0]).toMatchObject({ severity: "P0" });
  });

  it("已提交的检查项有标记", () => {
    render(
      <VisionFallback checks={checks} submitted={{ "s6.silhouette": "pass" }} onSubmit={() => {}} />,
    );
    expect(screen.getByText(/已提交：pass/)).toBeInTheDocument();
  });

  it("维度压低时预览立即变为不通过", async () => {
    render(<VisionFallback checks={checks} onSubmit={() => {}} />);
    await userEvent.selectOptions(screen.getByLabelText("可读性"), "1");
    expect(screen.getByText(/引擎判定：不通过/)).toBeInTheDocument();
  });

  it("无检查项时不渲染", () => {
    const { container } = render(<VisionFallback checks={[]} onSubmit={() => {}} />);
    expect(container.firstChild).toBeNull();
  });

  it("默认维度覆盖三项", () => {
    expect(DEFAULT_DIMENSIONS).toHaveLength(3);
  });
});
