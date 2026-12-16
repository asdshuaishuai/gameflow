import {
  actorFrameIndex,
  clipAt,
  clipDuration,
  moveClip,
  overlaps,
  rulerTicks,
  sample,
  snapCandidates,
  snapClip,
  toFrame,
  trimClip,
  type Clip,
  type Timeline,
} from "./director";

const clip = (id: string, start: number, end: number, props?: Record<string, unknown>): Clip => ({
  id, start, end, props,
});

const timeline: Timeline = {
  schemaVersion: 1, revision: 1, id: "tl_intro", title: "开场", fps: 12, duration: 10,
  resolution: { w: 1920, h: 1080 },
  tracks: [
    { id: "tr_cam", kind: "camera", clips: [clip("c1", 0, 4, { x: 10, y: 20, zoom: 1.5 })] },
    {
      id: "tr_char", kind: "actor",
      clips: [clip("c2", 0.5, 5, { x: 320, y: 480, zIndex: 10, flipH: true, anim: "walk", fps: 12, loop: true })],
    },
    {
      id: "tr_char2", kind: "actor",
      clips: [clip("c3", 0.5, 5, { x: 100, y: 400, zIndex: 5, anim: "idle", fps: 12 })],
    },
    { id: "tr_sfx", kind: "audio", clips: [{ id: "c4", start: 2, end: 3, ref: "a.ogg" }] },
  ],
};

describe("时间语义（修正 duration/start-end 二义性）", () => {
  it("时长永远由 end-start 推导", () => {
    expect(clipDuration(clip("c", 2, 5))).toBe(3);
  });

  it("clipAt 左闭右开", () => {
    const tr = timeline.tracks[0]!;
    expect(clipAt(tr, 2)?.id).toBe("c1");
    expect(clipAt(tr, 4)).toBeNull();
  });

  it("秒转帧用时间线 fps", () => {
    expect(toFrame(1.5, 12)).toBe(18);
  });
});

describe("拖拽", () => {
  it("移动保持时长", () => {
    const moved = moveClip(clip("c", 2, 5), 10);
    expect(moved.start).toBe(10);
    expect(clipDuration(moved)).toBe(3);
  });

  it("移动不允许负起点", () => {
    expect(moveClip(clip("c", 2, 5), -3).start).toBe(0);
  });

  it("修整左边缘不会越过右边缘", () => {
    const t = trimClip(clip("c", 2, 5), "left", 9);
    expect(t.start).toBeLessThan(t.end);
  });

  it("修整右边缘不会越过左边缘", () => {
    const t = trimClip(clip("c", 2, 5), "right", 0);
    expect(t.end).toBeGreaterThan(t.start);
  });
});

describe("重叠与吸附", () => {
  it("同轨重叠检测（排除自身）", () => {
    const tr = { id: "t", kind: "camera" as const, clips: [clip("c1", 0, 4)] };
    expect(overlaps(tr, 3, 5)).toBe(true);
    expect(overlaps(tr, 4, 6)).toBe(false);
    expect(overlaps(tr, 1, 2, "c1")).toBe(false);
  });

  it("吸附到片段边缘并保持时长", () => {
    const res = snapClip(2.95, 6, [3], 0.1);
    expect(res.snappedTo).toBe(3);
    expect(res.end - res.start).toBeCloseTo(3.05, 5);
  });

  it("终点吸附：start 相应前移", () => {
    const res = snapClip(1.98, 5.02, [5], 0.1);
    expect(res.snappedTo).toBe(5);
    expect(res.end).toBeCloseTo(5, 5);
    expect(res.end - res.start).toBeCloseTo(3.04, 5);
  });

  it("超出阈值不吸附", () => {
    expect(snapClip(2.5, 5.5, [3], 0.1).snappedTo).toBeNull();
  });

  it("候选点包含播放头与所有片段边缘", () => {
    const cands = snapCandidates(timeline.tracks, 2.5, 10);
    expect(cands).toContain(0);
    expect(cands).toContain(0.5);
    expect(cands).toContain(2.5); // 播放头
    expect(cands).toContain(10);
  });
});

describe("标尺刻度", () => {
  it("按像素密度自动选步长，避免挤在一起", () => {
    // 200px/秒：0.5 秒一格 = 100px（≥60px），步长 0.5
    const dense = rulerTicks(10, 200);
    expect(dense[1]! - dense[0]!).toBe(0.5);
    // 100px/秒：1 秒一格 = 100px，步长 1
    const mid = rulerTicks(10, 100);
    expect(mid[1]! - mid[0]!).toBe(1);
    // 5px/秒：20 秒一格才够 60px，而总时长只有 10 秒 → 只有 0 这一格
    const sparse = rulerTicks(10, 5);
    expect(sparse).toEqual([0]);
  });

  it("最后一个刻度不超过总时长", () => {
    const ticks = rulerTicks(10, 100);
    expect(ticks[ticks.length - 1]!).toBeLessThanOrEqual(10.0001);
  });
});

describe("预演采样", () => {
  const frames = { walk: 6, idle: 4 };

  it("采样相机与多个角色，按 zIndex 升序", () => {
    const snap = sample(timeline, 1, frames);
    expect(snap.camera?.zoom).toBe(1.5);
    expect(snap.actors).toHaveLength(2);
    expect(snap.actors[0]!.zIndex).toBe(5);
    expect(snap.actors[1]!.zIndex).toBe(10);
    expect(snap.actors[1]!.flipH).toBe(true);
  });

  it("音频片段只在时间窗内出现", () => {
    expect(sample(timeline, 1, frames).audio).toHaveLength(0);
    expect(sample(timeline, 2.5, frames).audio).toEqual(["a.ogg"]);
  });

  it("角色帧索引用片段 fps（不是时间线 fps）", () => {
    // 相对 t=0.5（clip.start）经过 0.25s，12fps → 3；6 帧循环 → 3
    const c = clip("c", 0.5, 5, { fps: 12, loop: true });
    expect(actorFrameIndex(c, 0.75, 6, true)).toBe(3);
    // 片段 fps 改成 6 → 0.25s 内只有 1 帧
    const c6 = clip("c", 0.5, 5, { fps: 6, loop: true });
    expect(actorFrameIndex(c6, 0.75, 6, true)).toBe(1);
  });

  it("非循环动画停在末帧", () => {
    const c = clip("c", 0, 5, { fps: 12, loop: false });
    expect(actorFrameIndex(c, 4, 6, false)).toBe(5);
  });

  it("采样确定性", () => {
    const a = sample(timeline, 3, frames);
    const b = sample(timeline, 3, frames);
    expect(JSON.stringify(a)).toBe(JSON.stringify(b));
  });
});
