import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { OnboardingPanel } from "./OnboardingPanel";

const base = {
  connected: true,
  hasProject: false,
  hasAgent: false,
  agentToolsReady: false,
  busy: false,
  onInitProject: () => {},
  onConnectAgent: () => {},
};

describe("OnboardingPanel（首次使用向导）", () => {
  it("说清不自带 AI、需要接入 ACP agent", () => {
    render(<OnboardingPanel {...base} />);
    expect(screen.getByText(/不自带 AI/)).toBeInTheDocument();
  });

  it("未初始化时显示初始化按钮，点击回调", async () => {
    const onInit = vi.fn();
    render(<OnboardingPanel {...base} onInitProject={onInit} />);
    await userEvent.click(screen.getByRole("button", { name: "初始化项目" }));
    expect(onInit).toHaveBeenCalled();
  });

  it("未连 agent 时显示连接按钮", async () => {
    const onConnect = vi.fn();
    render(<OnboardingPanel {...base} onConnectAgent={onConnect} />);
    await userEvent.click(screen.getByText(/连接 mock agent/));
    expect(onConnect).toHaveBeenCalled();
  });

  it("agent 已连但工具未就绪时给出明确警告", () => {
    render(
      <OnboardingPanel {...base} hasAgent={true} agentToolsReady={false} agentToolsHint="缺 --tools-bin" />,
    );
    expect(screen.getByText(/编排工具未就绪/)).toBeInTheDocument();
  });

  it("三步齐全时显示就绪提示", () => {
    render(
      <OnboardingPanel {...base} hasProject={true} hasAgent={true} agentToolsReady={true} />,
    );
    expect(screen.getByText(/一切就绪/)).toBeInTheDocument();
    // 已就绪时不再渲染初始化/连接按钮（strong 文本仍在，但按钮不存在）
    expect(screen.queryByRole("button", { name: "初始化项目" })).toBeNull();
  });
});
