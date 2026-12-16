import {
  QC_THRESHOLDS,
  checkQC,
  frameAt,
  loopDiff,
  onionFrames,
  onionOpacity,
  parseAnimationConfig,
  qcVerdict,
  type AnimationEntry,
} from "./frameInspector";
import type { AnimationConfig } from "./frameInspector";

const anim = (over: Partial<AnimationEntry> = {}): AnimationEntry => ({
  id: "C002_walk",
  character: "C002",
  state: "walk",
  frames: ["a.png", "b.png", "c.png", "d.png"],
  fps: 10,
  loop: true,
  ...over,
});

describe("parseAnimationConfig", () => {
  it("解析合法配置", () => {
    const cfg: AnimationConfig = {
      schemaVersion: 1,
      animations: [
        {
          id: "C002_walk", character: "C002", state: "walk",
          frames: ["f0.png", "f1.png"], fps: 12, loop: true,
          qc: { worst_bg_purity: 0.97, loop_diff: 0.04, baseline_drift_px: 0.8 },
          anchor: { x: 32, y: 60 },
        },
      ],
    };
    const { animations, problems } = parseAnimationConfig(cfg);
    expect(problems).toEqual([]);
    expect(animations).toHaveLength(1);
    expect(animations[0]!.fps).toBe(12);
    expect(animations[0]!.anchor).toEqual({ x: 32, y: 60 });
    expect(animations[0]!.qc?.worst_bg_purity).toBe(0.97);
  });

  it("坏条目跳过但记录问题（不静默吞掉）", () => {
    const { animations, problems } = parseAnimationConfig({
      animations: [
        { id: "ok", frames: ["a.png"], fps: 8, loop: false },
        { frames: ["a.png"] },              // 缺 id
        { id: "no-frames", frames: [] },    // 无帧
        "not-an-object",
      ],
    });
    expect(animations).toHaveLength(1);
    expect(problems).toHaveLength(3);
    expect(problems.join()).toContain("缺少 id");
    expect(problems.join()).toContain("没有帧");
  });

  it("缺 fps 时回退默认 12", () => {
    const { animations } = parseAnimationConfig({
      animations: [{ id: "x", frames: ["a.png"] }],
    });
    expect(animations[0]!.fps).toBe(12);
  });

  it("非对象输入返回问题", () => {
    expect(parseAnimationConfig(null).problems).toHaveLength(1);
    expect(parseAnimationConfig("{bad").problems).toHaveLength(1);
  });
});

describe("frameAt", () => {
  it("按 fps 推算帧号", () => {
    const a = anim({ fps: 10 }); // 每帧 100ms
    expect(frameAt(a, 0)).toBe(0);
    expect(frameAt(a, 99)).toBe(0);
    expect(frameAt(a, 100)).toBe(1);
    expect(frameAt(a, 250)).toBe(2);
  });

  it("循环动画取模", () => {
    const a = anim({ fps: 10, loop: true }); // 4 帧
    expect(frameAt(a, 400)).toBe(0);
    expect(frameAt(a, 450)).toBe(0);
    expect(frameAt(a, 500)).toBe(1);
  });

  it("非循环动画停在末帧", () => {
    const a = anim({ fps: 10, loop: false });
    expect(frameAt(a, 99999)).toBe(3);
  });
});

describe("onionFrames", () => {
  it("返回当前帧之前的 n 帧，按时间顺序", () => {
    expect(onionFrames(2, 4, 2, false)).toEqual([0, 1]);
    expect(onionFrames(3, 4, 1, false)).toEqual([2]);
  });

  it("循环动画可跨过首帧", () => {
    expect(onionFrames(0, 4, 1, true)).toEqual([3]);
    expect(onionFrames(1, 4, 2, true)).toEqual([3, 0]);
  });

  it("非循环动画在开头没有洋葱皮", () => {
    expect(onionFrames(0, 4, 2, false)).toEqual([]);
  });

  it("n 为 0 时返回空", () => {
    expect(onionFrames(2, 4, 0, true)).toEqual([]);
  });
});

describe("onionOpacity", () => {
  it("越远越淡，且有上下限", () => {
    const near = onionOpacity(1, 3);
    const far = onionOpacity(3, 3);
    expect(near).toBeGreaterThan(far);
    expect(far).toBeGreaterThanOrEqual(0.05);
    expect(near).toBeLessThanOrEqual(0.5);
  });
});

describe("QC 判定", () => {
  it("三项全达标 → pass", () => {
    expect(qcVerdict({ worst_bg_purity: 0.95, loop_diff: 0.05, baseline_drift_px: 1.0 })).toBe("pass");
  });

  it("任一项超标 → fail", () => {
    expect(qcVerdict({ worst_bg_purity: 0.5, loop_diff: 0.05, baseline_drift_px: 1.0 })).toBe("fail");
    expect(qcVerdict({ worst_bg_purity: 0.95, loop_diff: 0.5, baseline_drift_px: 1.0 })).toBe("fail");
    expect(qcVerdict({ worst_bg_purity: 0.95, loop_diff: 0.05, baseline_drift_px: 9 })).toBe("fail");
  });

  it("缺指标 → unknown（不能当通过）", () => {
    expect(qcVerdict({})).toBe("unknown");
    expect(qcVerdict({ worst_bg_purity: 0.95 })).toBe("unknown");
    expect(qcVerdict(undefined)).toBe("unknown");
  });

  it("单项判定含标签与数值", () => {
    const r = checkQC({ worst_bg_purity: 0.97 }, "worst_bg_purity");
    expect(r.ok).toBe(true);
    expect(r.label).toBe("抠像纯度");
    expect(r.value).toBe(0.97);
  });

  it("阈值与 Go 侧 gate 一致", () => {
    expect(QC_THRESHOLDS.worst_bg_purity.value).toBe(0.9);
    expect(QC_THRESHOLDS.loop_diff.value).toBe(0.1);
    expect(QC_THRESHOLDS.baseline_drift_px.value).toBe(2.0);
  });
});

describe("loopDiff", () => {
  it("完全相同 → 0", () => {
    const a = new Uint8ClampedArray([255, 0, 0, 255, 0, 255, 0, 255]);
    expect(loopDiff(a, a)).toBe(0);
  });

  it("完全不同 → 1", () => {
    const a = new Uint8ClampedArray([0, 0, 0, 255]);
    const b = new Uint8ClampedArray([255, 255, 255, 255]);
    expect(loopDiff(a, b)).toBe(1);
  });

  it("微小差异被忽略（压缩噪声）", () => {
    const a = new Uint8ClampedArray([100, 100, 100, 255]);
    const b = new Uint8ClampedArray([104, 103, 105, 255]);
    expect(loopDiff(a, b)).toBe(0);
  });

  it("尺寸不同返回 null（不猜）", () => {
    expect(loopDiff(new Uint8ClampedArray(4), new Uint8ClampedArray(8))).toBeNull();
    expect(loopDiff(new Uint8ClampedArray(0), new Uint8ClampedArray(0))).toBeNull();
  });
});
