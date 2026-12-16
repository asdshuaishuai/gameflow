/**
 * 导演台时间线的纯逻辑（docs/04 §2）。
 *
 * 与 Go 侧 internal/director 同构：时间单位是**秒**，片段有 start/end，
 * **没有 duration 字段**（旧原型 item.get("duration") 与 start/end 不一致，
 * 导致预演时长恒为 1 秒——这里用类型从根上排除）。
 */

export type TrackKind = "camera" | "actor" | "audio";

export interface Clip {
  id: string;
  start: number;
  end: number;
  shotId?: string;
  ref?: string;
  props?: Record<string, unknown>;
}

export interface Track {
  id: string;
  kind: TrackKind;
  clips: Clip[];
}

export interface Timeline {
  schemaVersion: number;
  revision: number;
  id: string;
  title: string;
  fps: number;
  duration: number;
  resolution: { w: number; h: number };
  tracks: Track[];
}

export const TRACK_LABEL: Record<TrackKind, string> = {
  camera: "相机",
  actor: "角色",
  audio: "音频",
};

export const TRACK_ICON: Record<TrackKind, string> = {
  camera: "◎",
  actor: "☺",
  audio: "♪",
};

/** 片段时长永远由 end - start 推导（不存在独立字段）。 */
export function clipDuration(c: Clip): number {
  return c.end - c.start;
}

/** 某轨道在时刻 t 生效的片段（左闭右开）。 */
export function clipAt(track: Track, t: number): Clip | null {
  for (const c of track.clips) {
    if (t >= c.start && t < c.end) return c;
  }
  return null;
}

/** 移动片段：只改 start，**保持时长**。 */
export function moveClip(c: Clip, newStart: number, minStart = 0): Clip {
  const dur = clipDuration(c);
  const start = Math.max(minStart, newStart);
  return { ...c, start, end: start + dur };
}

/** 修整边缘：left 改 start、right 改 end，保证 end > start。 */
export function trimClip(c: Clip, edge: "left" | "right", value: number, minDuration = 1 / 12): Clip {
  if (edge === "left") {
    const maxStart = c.end - minDuration;
    return { ...c, start: Math.max(0, Math.min(value, maxStart)) };
  }
  const minEnd = c.start + minDuration;
  return { ...c, end: Math.max(minEnd, value) };
}

/** 判断区间是否与该轨道已有片段重叠（排除自身）。 */
export function overlaps(track: Track, start: number, end: number, excludeId?: string): boolean {
  return track.clips.some(
    (c) => c.id !== excludeId && start < c.end - 1e-9 && c.start < end - 1e-9,
  );
}

export interface SnapResult {
  start: number;
  end: number;
  snappedTo: number | null;
}

/** 吸附到候选时刻（片段边缘/播放头/0），保持时长。 */
export function snapClip(start: number, end: number, candidates: number[], threshold: number): SnapResult {
  const dur = end - start;
  if (threshold <= 0) return { start, end, snappedTo: null };

  let best = Number.POSITIVE_INFINITY;
  let bestVal = 0;
  for (const c of candidates) {
    const d = Math.abs(start - c);
    if (d < best && d <= threshold) {
      best = d;
      bestVal = c;
    }
  }
  if (best !== Number.POSITIVE_INFINITY) {
    return { start: bestVal, end: bestVal + dur, snappedTo: bestVal };
  }

  for (const c of candidates) {
    const d = Math.abs(end - c);
    if (d < best && d <= threshold) {
      best = d;
      bestVal = c;
    }
  }
  if (best !== Number.POSITIVE_INFINITY) {
    const newStart = Math.max(0, bestVal - dur);
    return { start: newStart, end: newStart + dur, snappedTo: bestVal };
  }
  return { start, end, snappedTo: null };
}

/** 时间线上的全部候选吸附点（各片段边缘 + 0 + 总时长）。 */
export function snapCandidates(tracks: Track[], playhead: number, duration: number): number[] {
  const set = new Set<number>([0, duration, playhead]);
  for (const tr of tracks) {
    for (const c of tr.clips) {
      set.add(c.start);
      set.add(c.end);
    }
  }
  return [...set].sort((a, b) => a - b);
}

/** 秒 → 帧号（时间线级 fps）。 */
export function toFrame(t: number, fps: number): number {
  return Math.floor(t * fps);
}

/**
 * 标尺刻度：按可用像素宽度自动选"每格几秒"，避免刻度挤成一片。
 * 返回秒刻度数组。
 */
export function rulerTicks(duration: number, pxPerSecond: number, minGapPx = 60): number[] {
  const steps = [0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 30, 60];
  let step = steps[steps.length - 1]!;
  for (const s of steps) {
    if (s * pxPerSecond >= minGapPx) {
      step = s;
      break;
    }
  }
  const out: number[] = [];
  for (let t = 0; t <= duration + 1e-9; t += step) {
    out.push(Math.round(t * 1000) / 1000);
  }
  return out;
}

/** 预演采样（与 Go 的 Sample 同构），用于浏览器端逐帧渲染。 */
export interface SnapshotActor {
  trackId: string;
  clipId: string;
  shotId?: string;
  x: number;
  y: number;
  zIndex: number;
  flipH: boolean;
  anim?: string;
  frameIdx: number;
}

export interface Snapshot {
  t: number;
  camera: { x: number; y: number; zoom: number; ease?: string } | null;
  actors: SnapshotActor[];
  audio: string[];
}

function nums(props: Record<string, unknown> | undefined) {
  const n = (k: string, def = 0) => {
    const v = props?.[k];
    return typeof v === "number" ? v : def;
  };
  const s = (k: string) => (typeof props?.[k] === "string" ? (props![k] as string) : "");
  const b = (k: string, def = false) => (typeof props?.[k] === "boolean" ? (props![k] as boolean) : def);
  return { n, s, b };
}

/** 角色动画帧索引：用片段 props.fps（不是时间线 fps）。 */
export function actorFrameIndex(clip: Clip, t: number, frames: number, loop: boolean, fallbackFPS = 12): number {
  if (frames <= 0) return 0;
  const { n } = nums(clip.props);
  let fps = n("fps", fallbackFPS);
  if (fps <= 0) fps = fallbackFPS;
  const rel = Math.max(0, t - clip.start);
  const idx = Math.floor(rel * fps);
  if (loop) return ((idx % frames) + frames) % frames;
  return Math.min(idx, frames - 1);
}

/** 采样时刻 t 的预演状态。图层按 zIndex 升序（先画底层）。 */
export function sample(tl: Timeline, t: number, animFrames: Record<string, number> = {}): Snapshot {
  const snap: Snapshot = { t, camera: null, actors: [], audio: [] };
  const tt = Math.max(0, t);

  for (const tr of tl.tracks) {
    const c = clipAt(tr, tt);
    if (!c) continue;
    const { n, s, b } = nums(c.props);
    if (tr.kind === "camera") {
      snap.camera = { x: n("x"), y: n("y"), zoom: n("zoom", 1) || 1, ease: s("ease") };
    } else if (tr.kind === "actor") {
      const anim = s("anim");
      const frames = animFrames[anim] ?? 0;
      snap.actors.push({
        trackId: tr.id,
        clipId: c.id,
        shotId: c.shotId,
        x: n("x"),
        y: n("y"),
        zIndex: n("zIndex"),
        flipH: b("flipH"),
        anim,
        frameIdx: actorFrameIndex(c, tt, frames, b("loop", true)),
      });
    } else if (tr.kind === "audio") {
      snap.audio.push(c.ref ?? "");
    }
  }
  snap.actors.sort((a, b) => a.zIndex - b.zIndex);
  return snap;
}
