import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FrameInspector } from "./FrameInspector";
import type { AnimationEntry } from "./frameInspector";

const anim: AnimationEntry = {
  id: "C002_walk",
  character: "C002",
  state: "walk",
  frames: ["f0.png", "f1.png", "f2.png", "f3.png"],
  fps: 10,
  loop: true,
  qc: { worst_bg_purity: 0.97, loop_diff: 0.04, baseline_drift_px: 0.8 },
  anchor: { x: 32, y: 60 },
};

function setup(props: Partial<React.ComponentProps<typeof FrameInspector>> = {}) {
  const onSend = vi.fn();
  const view = render(<FrameInspector animations={[anim]} onSendToAgent={onSend} {...props} />);
  return { onSend, container: view.container };
}

describe("FrameInspector", () => {
  it("展示动画信息与 QC 三项指标", () => {
    setup();
    expect(screen.getByText(/10 fps · 4 帧 · 循环/)).toBeInTheDocument();
    expect(screen.getByText(/抠像纯度 0.97 ✓/)).toBeInTheDocument();
    expect(screen.getByText(/循环差异 0.04 ✓/)).toBeInTheDocument();
    expect(screen.getByText(/基线漂移 0.8 ✓/)).toBeInTheDocument();
    expect(screen.getByText("QC 达标")).toBeInTheDocument();
  });

  it("QC 不达标时显示未达标", () => {
    setup({
      animations: [{ ...anim, qc: { worst_bg_purity: 0.3, loop_diff: 0.04, baseline_drift_px: 0.8 } }],
    });
    expect(screen.getByText("QC 未达标")).toBeInTheDocument();
  });

  it("QC 缺数据时显示数据缺失（不冒充达标）", () => {
    setup({ animations: [{ ...anim, qc: undefined }] });
    expect(screen.getByText("QC 数据缺失")).toBeInTheDocument();
  });

  it("胶片条列出全部帧，点击可跳转", async () => {
    setup();
    const strip = screen.getByLabelText("胶片条");
    expect(strip.querySelectorAll("button")).toHaveLength(4);
    await userEvent.click(screen.getByTitle("第 3 帧"));
    expect(screen.getByLabelText("当前帧号").textContent).toMatch(/3 \/ 4/);
  });

  it("逐帧按钮在边界禁用", async () => {
    setup();
    expect(screen.getByRole("button", { name: "◀" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "▶" }));
    expect(screen.getByRole("button", { name: "◀" })).toBeEnabled();
    expect(screen.getByLabelText("当前帧号").textContent).toMatch(/2 \/ 4/);
  });

  it("播放/暂停切换", async () => {
    setup();
    await userEvent.click(screen.getByRole("button", { name: "播放" }));
    expect(screen.getByRole("button", { name: "暂停" })).toBeInTheDocument();
  });

  it("洋葱皮开关控制叠加层数量", async () => {
    const { container } = setup();
    expect(container.querySelectorAll(".fi__onion")).toHaveLength(0);
    const onionToggle = screen.getAllByRole("checkbox")[0]!;
    await userEvent.click(onionToggle);
    // 当前帧 0、循环 → 洋葱皮 1 帧 = 最后一帧
    expect(container.querySelectorAll(".fi__onion")).toHaveLength(1);
  });

  it("切换动画时重置帧号", async () => {
    const other: AnimationEntry = { ...anim, id: "C003_walk", frames: ["g0.png", "g1.png"] };
    render(<FrameInspector animations={[anim, other]} onSendToAgent={() => {}} />);
    await userEvent.click(screen.getByRole("button", { name: "▶" }));
    await userEvent.selectOptions(screen.getByLabelText("选择动画"), "C003_walk");
    expect(screen.getByLabelText("当前帧号").textContent).toMatch(/1 \/ 2/);
  });

  it("「这帧有问题」把帧号与提示交给上层", async () => {
    const { onSend } = setup();
    await userEvent.click(screen.getByRole("button", { name: "▶" }));
    await userEvent.click(screen.getByRole("button", { name: "这帧有问题" }));
    expect(onSend).toHaveBeenCalledWith(1, expect.stringContaining("第 2 帧"));
  });

  it("没有动画时给出空态提示", () => {
    render(<FrameInspector animations={[]} />);
    expect(screen.getByText(/还没有动画配置/)).toBeInTheDocument();
  });

  it("缩放档位可切换", async () => {
    setup();
    await userEvent.selectOptions(screen.getByLabelText("缩放"), "4");
    const img = screen.getByAltText("第 1 帧") as HTMLImageElement;
    expect(img.style.width).toBe("400%");
    expect(img.style.imageRendering).toBe("pixelated");
  });
});
