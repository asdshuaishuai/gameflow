/**
 * 帧动画查看器的数据与推导（docs/04 §3、docs/06 §4.4）。
 *
 * 全部是纯函数：解析配置表、推算帧序列、判定 QC、计算播放/洋葱皮索引。
 * 组件只负责渲染，逻辑在这里可被完整单测。
 */

/** 动画配置表（docs/06 §4.4 的 schema）。 */
export interface AnimationConfig {
  schemaVersion: number;
  animations: AnimationEntry[];
}

export interface AnimationEntry {
  id: string;
  character: string;
  state: string;
  /** 帧图片的相对项目根路径，按播放顺序排列。 */
  frames: string[];
  fps: number;
  loop: boolean;
  flipHReuse?: boolean;
  sourceClip?: string;
  recipe?: string;
  qc?: QCMetrics;
  /** 脚部质心（图集用），用于锚点/基线叠加。 */
  anchor?: { x: number; y: number };
}

/** QC 指标（对应阶段 8 的 L1 阈值）。 */
export interface QCMetrics {
  worst_bg_purity?: number;
  loop_diff?: number;
  baseline_drift_px?: number;
}

/** 阶段 8 的阈值（与 Go 侧 gate 的 s8.qc.thresholds 一致）。 */
export const QC_THRESHOLDS = {
  worst_bg_purity: { op: "ge", value: 0.9, label: "抠像纯度" },
  loop_diff: { op: "le", value: 0.1, label: "循环差异" },
  baseline_drift_px: { op: "le", value: 2.0, label: "基线漂移" },
} as const;

export type QCVerdict = "pass" | "fail" | "unknown";

export interface QCResult {
  key: keyof QCMetrics;
  label: string;
  value: number | null;
  ok: boolean;
  unit?: string;
}

/** 判定单个 QC 指标是否达标；缺值记 unknown 而不是 pass。 */
export function checkQC(metrics: QCMetrics | undefined, key: keyof QCMetrics): QCResult {
  const spec = QC_THRESHOLDS[key];
  const value = metrics?.[key] ?? null;
  if (value === null) {
    return { key, label: spec.label, value: null, ok: false };
  }
  const ok = spec.op === "ge" ? value >= spec.value : value <= spec.value;
  return { key, label: spec.label, value, ok };
}

/** 全部 QC 指标；任一缺值或未达标 → fail。 */
export function qcVerdict(metrics: QCMetrics | undefined): QCVerdict {
  const keys = Object.keys(QC_THRESHOLDS) as Array<keyof QCMetrics>;
  const results = keys.map((k) => checkQC(metrics, k));
  if (results.some((r) => r.value === null)) return "unknown";
  return results.every((r) => r.ok) ? "pass" : "fail";
}

/**
 * 解析动画配置表。宽松解析：坏条目跳过而不是整体失败，
 * 但会把问题记进 problems 供 UI 提示（不能静默吞掉数据错误）。
 */
export function parseAnimationConfig(raw: unknown): {
  animations: AnimationEntry[];
  problems: string[];
} {
  const problems: string[] = [];
  if (!raw || typeof raw !== "object") {
    return { animations: [], problems: ["配置表不是 JSON 对象"] };
  }
  const obj = raw as Record<string, unknown>;
  const list = obj.animations;
  if (!Array.isArray(list)) {
    return { animations: [], problems: ["缺少 animations 数组"] };
  }

  const out: AnimationEntry[] = [];
  list.forEach((item, i) => {
    if (!item || typeof item !== "object") {
      problems.push(`第 ${i + 1} 条不是对象`);
      return;
    }
    const a = item as Record<string, unknown>;
    const id = typeof a.id === "string" ? a.id : "";
    if (!id) {
      problems.push(`第 ${i + 1} 条缺少 id`);
      return;
    }
    const frames = Array.isArray(a.frames) ? a.frames.filter((f): f is string => typeof f === "string") : [];
    if (frames.length === 0) {
      problems.push(`${id}: 没有帧`);
      return;
    }
    const fps = typeof a.fps === "number" && a.fps > 0 ? a.fps : 12;
    out.push({
      id,
      character: typeof a.character === "string" ? a.character : "",
      state: typeof a.state === "string" ? a.state : "",
      frames,
      fps,
      loop: a.loop !== false,
      flipHReuse: a.flipHReuse === true,
      sourceClip: typeof a.sourceClip === "string" ? a.sourceClip : undefined,
      recipe: typeof a.recipe === "string" ? a.recipe : undefined,
      qc: (a.qc as QCMetrics) ?? undefined,
      anchor: parseAnchor(a.anchor),
    });
  });
  return { animations: out, problems };
}

function parseAnchor(v: unknown): { x: number; y: number } | undefined {
  if (!v || typeof v !== "object") return undefined;
  const o = v as Record<string, unknown>;
  if (typeof o.x !== "number" || typeof o.y !== "number") return undefined;
  return { x: o.x, y: o.y };
}

/** 帧时长（毫秒）。 */
export function frameDurationMs(fps: number): number {
  if (!fps || fps <= 0) return 1000 / 12;
  return 1000 / fps;
}

/**
 * 给定已流逝时间，算当前帧索引。
 * 循环动画取模；非循环在末帧停住（不越界）。
 */
export function frameAt(anim: AnimationEntry, elapsedMs: number): number {
  const n = anim.frames.length;
  if (n === 0) return 0;
  const idx = Math.floor(elapsedMs / frameDurationMs(anim.fps));
  if (anim.loop) return ((idx % n) + n) % n;
  return Math.min(Math.max(idx, 0), n - 1);
}

/** 洋葱皮：当前帧之前的 n 帧（按时间顺序，最旧的在前）。 */
export function onionFrames(current: number, total: number, n: number, loop: boolean): number[] {
  if (n <= 0 || total <= 0) return [];
  const out: number[] = [];
  for (let i = n; i >= 1; i--) {
    let idx = current - i;
    if (idx < 0) {
      if (!loop) continue;
      idx = total + idx;
    }
    if (idx >= 0 && idx < total) out.push(idx);
  }
  return out;
}

/** 洋葱皮透明度：越远越淡。 */
export function onionOpacity(distance: number, maxDistance: number): number {
  if (maxDistance <= 0) return 0;
  const ratio = (maxDistance - distance + 1) / (maxDistance + 1);
  return Math.max(0.05, Math.min(0.5, 0.5 * ratio));
}

/**
 * 首尾帧差异（loop_diff 的直观版本）：逐像素比较两张同尺寸图。
 *
 * 返回 0..1 的差异比例；尺寸不同返回 null（无法比较，不猜）。
 */
export function loopDiff(a: Uint8ClampedArray, b: Uint8ClampedArray): number | null {
  if (a.length !== b.length || a.length === 0) return null;
  let diff = 0;
  const pixels = a.length / 4;
  for (let i = 0; i < a.length; i += 4) {
    const dr = Math.abs(a[i]! - b[i]!);
    const dg = Math.abs(a[i + 1]! - b[i + 1]!);
    const db = Math.abs(a[i + 2]! - b[i + 2]!);
    // 任一通道差异明显即算这一像素不同（阈值 8/255，避免压缩噪声）
    if (Math.max(dr, dg, db) > 8) diff++;
  }
  return diff / pixels;
}

/** 缩放档位（docs/04 §3.4）。 */
export const ZOOM_LEVELS = [0, 1, 2, 4, 8] as const; // 0 = 适应
