import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConnectionPanel } from "./ConnectionPanel";
import type { AgentState } from "../bridge/protocol";

function agent(overrides: Partial<AgentState["capabilities"]> = {}): AgentState {
  return {
    id: "mock",
    info: { id: "mock", name: "mock-acp-agent", title: "", version: "0.1.0-m0" },
    capabilities: {
      promptImage: true,
      loadSession: true,
      mcpHttp: true,
      mcpSse: false,
      sessionResume: true,
      sessionClose: true,
      sessionList: false,
      sessionDelete: false,
      sessionSystemPrompt: false,
      sessionConfigOptions: false,
      authMethods: [],
      ...overrides,
    },
  };
}

describe("ConnectionPanel", () => {
  it("列出 agent 与能力矩阵，缺失能力显示影响说明", () => {
    render(
      <ConnectionPanel
        agents={[agent()]}
        connected
        busy={false}
        onConnect={() => {}}
        onDisconnect={() => {}}
      />,
    );

    expect(screen.getByText("mock-acp-agent")).toBeInTheDocument();
    // 支持的显示 ✓
    const rows = screen.getAllByRole("row");
    expect(rows.length).toBeGreaterThan(0);
    // 配置项缺失 → 显示降级影响
    expect(screen.getByText("不显示模式/模型选择器")).toBeInTheDocument();
  });

  it("核心未连接时禁用连接按钮并给出提示", () => {
    render(
      <ConnectionPanel
        agents={[]}
        connected={false}
        busy={false}
        error="未连接核心：缺少桥"
        onConnect={() => {}}
        onDisconnect={() => {}}
      />,
    );
    expect(screen.getByRole("button", { name: /连接 mock agent/ })).toBeDisabled();
    expect(screen.getByText(/未连接核心/)).toBeInTheDocument();
  });

  it("断开按钮回调对应 agent id", async () => {
    const onDisconnect = vi.fn();
    render(
      <ConnectionPanel
        agents={[agent()]}
        connected
        busy={false}
        onConnect={() => {}}
        onDisconnect={onDisconnect}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "断开" }));
    expect(onDisconnect).toHaveBeenCalledWith("mock");
  });
});
