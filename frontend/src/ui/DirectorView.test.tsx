import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { DirectorView } from "./DirectorView";
import type { Timeline } from "./director";

const timeline: Timeline = {
  schemaVersion: 1, revision: 2, id: "tl_intro", title: "开场演出",
  fps: 12, duration: 10, resolution: { w: 1920, h: 1080 },
  tracks: [
    {
      id: "tr_cam", kind: "camera",
      clips: [{ id: "c1", start: 0, end: 4, shotId: "shot_open", props: { x: 0, y: 0, zoom: 1.5 } }],
    },
    {
      id: "tr_char", kind: "actor",
      clips: [{
        id: "c2", start: 0.5, end: 5, shotId: "shot_enter",
        props: { x: 320, y: 480, zIndex: 10, flipH: true, anim: "walk", fps: 12, loop: true },
      }],
    },
    { id: "tr_sfx", kind: "audio", clips: [{ id: "c3", start: 2, end: 3, ref: "a.ogg" }] },
  ],
};

describe("DirectorView", () => {
  it("展示时间线元信息与轨道", () => {
    render(<DirectorView timeline={timeline} />);
    expect(screen.getByText("开场演出")).toBeInTheDocument();
    expect(screen.getByText(/12fps · 10s · 1920×1080 · 3 轨/)).toBeInTheDocument();
    expect(screen.getByText("tr_cam")).toBeInTheDocument();
    expect(screen.getByText("tr_char")).toBeInTheDocument();
    expect(screen.getByText("tr_sfx")).toBeInTheDocument();
    // 轨道类型中文标签
    expect(screen.getByText("相机")).toBeInTheDocument();
    expect(screen.getByText("角色")).toBeInTheDocument();
    expect(screen.getByText("音频")).toBeInTheDocument();
  });

  it("片段以 start/end 定位（宽度随时长变化）", () => {
    render(<DirectorView timeline={timeline} />);
    const clip = screen.getByText("shot_open").closest("button")!;
    // 0–4 秒，80px/秒 → 宽 320px
    expect(clip.style.width).toBe("320px");
    expect(clip.style.left).toBe("0px");
  });

  it("flipH 片段带镜像角标", () => {
    render(<DirectorView timeline={timeline} />);
    expect(screen.getByTitle("水平镜像")).toBeInTheDocument();
  });

  it("点击片段跳转播放头并选中", async () => {
    render(<DirectorView timeline={timeline} />);
    await userEvent.click(screen.getByText("shot_enter").closest("button")!);
    expect(screen.getByLabelText("播放头").textContent).toMatch(/0\.50s/);
  });

  it("传输条逐帧步进按时间线 fps", async () => {
    render(<DirectorView timeline={timeline} />);
    await userEvent.click(screen.getByRole("button", { name: "帧 ▶" }));
    // 1/12 ≈ 0.08
    expect(screen.getByLabelText("播放头").textContent).toMatch(/0\.08s/);
  });

  it("停止回到 0", async () => {
    render(<DirectorView timeline={timeline} />);
    await userEvent.click(screen.getByRole("button", { name: "帧 ▶" }));
    await userEvent.click(screen.getByRole("button", { name: "停止" }));
    expect(screen.getByLabelText("播放头").textContent).toMatch(/0\.00s/);
  });

  it("预演显示当前生效的角色与相机", async () => {
    render(<DirectorView timeline={timeline} animFrames={{ walk: 6 }} />);
    await userEvent.click(screen.getByText("shot_enter").closest("button")!);
    expect(screen.getByText(/walk#/)).toBeInTheDocument();
    expect(screen.getByText(/相机 zoom 1\.5/)).toBeInTheDocument();
  });

  it("点击标尺刻度跳转", async () => {
    render(<DirectorView timeline={timeline} />);
    await userEvent.click(screen.getByTitle("跳到 1s"));
    expect(screen.getByLabelText("播放头").textContent).toMatch(/1\.00s/);
  });

  it("无时间线时空态", () => {
    render(<DirectorView timeline={null} />);
    expect(screen.getByText(/还没有时间线/)).toBeInTheDocument();
  });

  it("播放按钮切换", async () => {
    render(<DirectorView timeline={timeline} />);
    await userEvent.click(screen.getByRole("button", { name: "播放" }));
    expect(screen.getByRole("button", { name: "暂停" })).toBeInTheDocument();
  });
});
