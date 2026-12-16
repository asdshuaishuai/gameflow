import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { CommandPalette } from "./CommandPalette";
import { BASE_COMMANDS, stageCommands } from "./commandPalette";

const commands = [
  ...BASE_COMMANDS,
  ...stageCommands([
    { id: 1, name: "立项", status: "signed" },
    { id: 4, name: "数值设计", status: "running" },
  ]),
];

describe("CommandPalette", () => {
  it("关闭时不渲染", () => {
    const { container } = render(
      <CommandPalette commands={commands} open={false} onClose={() => {}} onRun={() => {}} />,
    );
    expect(container.firstChild).toBeNull();
  });

  it("打开时显示分组与命令", () => {
    render(<CommandPalette commands={commands} open onClose={() => {}} onRun={() => {}} />);
    expect(screen.getByLabelText("搜索命令")).toBeInTheDocument();
    expect(screen.getByText("动作")).toBeInTheDocument();
    expect(screen.getByText("跳转")).toBeInTheDocument();
    expect(screen.getByText(/重跑门禁/)).toBeInTheDocument();
  });

  it("输入过滤命令", async () => {
    render(<CommandPalette commands={commands} open onClose={() => {}} onRun={() => {}} />);
    await userEvent.type(screen.getByLabelText("搜索命令"), "签署");
    expect(screen.getByText(/签署当前阶段/)).toBeInTheDocument();
    expect(screen.queryByText(/连接 agent/)).toBeNull();
  });

  it("Enter 执行第一条", async () => {
    const onRun = vi.fn();
    const onClose = vi.fn();
    render(<CommandPalette commands={commands} open onClose={onClose} onRun={onRun} />);
    await userEvent.type(screen.getByLabelText("搜索命令"), "诊断");
    await userEvent.keyboard("{Enter}");
    expect(onRun).toHaveBeenCalled();
    expect(onRun.mock.calls[0]![0].title).toContain("诊断");
    expect(onClose).toHaveBeenCalled();
  });

  it("↓ 移动高亮，Enter 执行第二项", async () => {
    const onRun = vi.fn();
    render(<CommandPalette commands={commands} open onClose={() => {}} onRun={onRun} />);
    const input = screen.getByLabelText("搜索命令");
    await userEvent.type(input, "阶");
    await userEvent.keyboard("{ArrowDown}{Enter}");
    expect(onRun).toHaveBeenCalled();
  });

  it("Esc 关闭", async () => {
    const onClose = vi.fn();
    render(<CommandPalette commands={commands} open onClose={onClose} onRun={() => {}} />);
    await userEvent.type(screen.getByLabelText("搜索命令"), "{Escape}");
    expect(onClose).toHaveBeenCalled();
  });

  it("点击命令执行", async () => {
    const onRun = vi.fn();
    render(<CommandPalette commands={commands} open onClose={() => {}} onRun={onRun} />);
    await userEvent.click(screen.getByText(/运行到里程碑/));
    expect(onRun).toHaveBeenCalled();
  });

  it("无匹配时给出提示", async () => {
    render(<CommandPalette commands={commands} open onClose={() => {}} onRun={() => {}} />);
    await userEvent.type(screen.getByLabelText("搜索命令"), "zzzzzzz");
    expect(screen.getByText(/没有匹配的命令/)).toBeInTheDocument();
  });

  it("显示快捷键提示与参数提示", () => {
    render(<CommandPalette commands={commands} open onClose={() => {}} onRun={() => {}} />);
    expect(screen.getByText("?")).toBeInTheDocument();
  });

  it("键盘提示脚注可见", () => {
    render(<CommandPalette commands={commands} open onClose={() => {}} onRun={() => {}} />);
    expect(screen.getByText(/↑↓ 选择/)).toBeInTheDocument();
  });
});
