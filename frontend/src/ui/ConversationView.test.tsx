import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConversationView } from "./ConversationView";
import type { ConvItem } from "./conversation";
import type { PermissionPayload } from "../bridge/protocol";

const items: ConvItem[] = [
  { kind: "thought", text: "先读文档" },
  { kind: "message", text: "已完成数值表" },
  { kind: "tool", title: "读文件", status: "completed" },
];

function setup(props: Partial<React.ComponentProps<typeof ConversationView>> = {}) {
  const onSend = vi.fn();
  const onCancel = vi.fn();
  const onPermission = vi.fn();
  render(
    <ConversationView
      items={items}
      running={false}
      permission={null}
      busy={false}
      onSend={onSend}
      onCancel={onCancel}
      onPermission={onPermission}
      {...props}
    />,
  );
  return { onSend, onCancel, onPermission };
}

describe("ConversationView", () => {
  it("渲染思考 / 消息 / 工具三类条目", () => {
    setup();
    expect(screen.getByText("思考")).toBeInTheDocument();
    expect(screen.getByText("已完成数值表")).toBeInTheDocument();
    expect(screen.getByText("读文件")).toBeInTheDocument();
  });

  it("Enter 发送并清空输入框", async () => {
    const { onSend } = setup();
    const input = screen.getByLabelText("输入");
    await userEvent.type(input, "补充一点{Enter}");
    expect(onSend).toHaveBeenCalledWith("补充一点");
    expect((input as HTMLTextAreaElement).value).toBe("");
  });

  it("空输入不能发送", () => {
    setup();
    expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
  });

  it("运行中显示状态并可立即打断", async () => {
    const { onCancel } = setup({ running: true });
    expect(screen.getByText("运行中…")).toBeInTheDocument();
    const cancel = screen.getByRole("button", { name: "立即打断" });
    expect(cancel).toBeEnabled();
    await userEvent.click(cancel);
    expect(onCancel).toHaveBeenCalled();
  });

  it("空闲时打断按钮不可用", () => {
    setup({ running: false });
    expect(screen.getByRole("button", { name: "立即打断" })).toBeDisabled();
  });

  it("权限卡展示选项并回传 optionId，拒绝回传 undefined", async () => {
    const permission: PermissionPayload = {
      type: "agent.permission",
      requestId: 7,
      agentId: "mock",
      title: "覆盖已签署产出",
      options: [
        { id: "allow-once", name: "允许一次", kind: "allow_once" },
        { id: "reject-once", name: "拒绝一次", kind: "reject_once" },
      ],
    };
    const { onPermission } = setup({ permission });

    expect(screen.getByText(/覆盖已签署产出/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "允许一次" }));
    expect(onPermission).toHaveBeenCalledWith("allow-once");

    await userEvent.click(screen.getByRole("button", { name: "拒绝" }));
    expect(onPermission).toHaveBeenCalledWith(undefined);
  });

  it("无会话时显示空状态提示", () => {
    setup({ items: [] });
    expect(screen.getByText(/还没有对话/)).toBeInTheDocument();
  });
});

describe("编排卡片就地动作", () => {
  it("渲染动作按钮并回调", async () => {
    const onAction = vi.fn();
    const items = [
      {
        kind: "orchestration" as const,
        stage: "review",
        title: "审查 · 第 1 轮",
        summary: "FAIL",
        tone: "fail" as const,
        actions: [{ id: "revise", label: "带意见返修", kind: "revise" as const }],
      },
    ];
    render(
      <ConversationView
        items={items}
        running={false}
        busy={false}
        onSend={() => {}}
        onCancel={() => {}}
        onPermission={() => {}}
        onAction={onAction}
      />,
    );
    await userEvent.click(screen.getByText("带意见返修"));
    expect(onAction).toHaveBeenCalledWith({ id: "revise", label: "带意见返修", kind: "revise" });
  });

  it("无 onAction 时不渲染动作区（向后兼容）", () => {
    const items = [
      {
        kind: "orchestration" as const,
        stage: "gate",
        title: "门禁",
        summary: "未通过",
        tone: "fail" as const,
        actions: [{ id: "diagnose", label: "查看诊断", kind: "diagnose" as const }],
      },
    ];
    render(
      <ConversationView
        items={items}
        running={false}
        busy={false}
        onSend={() => {}}
        onCancel={() => {}}
        onPermission={() => {}}
      />,
    );
    expect(screen.queryByText("查看诊断")).toBeNull();
  });
});
