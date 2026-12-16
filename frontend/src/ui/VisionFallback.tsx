import { useState } from "react";

export interface VisionCheck {
  checkId: string;
  title: string;
  /** 证据文件路径（给评审者看图的依据）。 */
  paths: string[];
}

export interface VisionFallbackProps {
  checks: VisionCheck[];
  /** 已提交的评分卡：checkId → verdict。 */
  submitted?: Record<string, string>;
  busy?: boolean;
  onSubmit: (
    checkId: string,
    dimensions: Record<string, number>,
    anomalies: { region: string; description: string; severity: string }[],
  ) => void;
}

/** 0..3 分的可选档位（与引擎判定口径一致）。 */
export const SCORE_LABELS = ["0 不可用", "1 差", "2 可接受", "3 好"] as const;
export const DEFAULT_DIMENSIONS = ["可读性", "完整性", "一致性"];

/** 引擎判定规则（与 internal/vision.Compute 一致，供 UI 预告结果）。 */
export function previewVerdict(
  dimensions: Record<string, number>,
  anomalies: { severity: string }[],
): "pass" | "fail" {
  if (anomalies.some((a) => a.severity === "P0")) return "fail";
  if (Object.values(dimensions).some((v) => v <= 1)) return "fail";
  return "pass";
}

/**
 * 人工视觉评分卡（docs/03 §6.4 的兜底路径）。
 *
 * 为什么需要它：L2 证据必须由"看过图的人"给出结论。若 agent 不可用
 * （未配置 / 不可达 / 环境损坏），阶段会永远卡在"L2 缺评分卡 → error"，
 * 整条流水线停住。人可以直接看图并提交评分卡。
 *
 * 边界：这不是给 agent 开后门——评分规则仍由引擎计算，
 * 自报 verdict 与引擎不一致会被 Core 拒绝。
 */
export function VisionFallback({ checks, submitted = {}, busy, onSubmit }: VisionFallbackProps) {
  const [active, setActive] = useState(checks[0]?.checkId ?? "");
  const [scores, setScores] = useState<Record<string, number>>(
    Object.fromEntries(DEFAULT_DIMENSIONS.map((d) => [d, 3])),
  );
  const [p0, setP0] = useState(false);
  const [note, setNote] = useState("");

  if (checks.length === 0) return null;

  const current = checks.find((c) => c.checkId === active) ?? checks[0]!;
  const done = submitted[current.checkId];
  const anomalies = p0
    ? [{ region: "整体", description: note || "存在 P0 问题", severity: "P0" }]
    : note.trim()
      ? [{ region: "整体", description: note, severity: "P2" }]
      : [];
  const verdict = previewVerdict(scores, anomalies);

  return (
    <section className="panel visionfallback" aria-label="人工视觉评分">
      <header className="vf__head">
        <h2>人工视觉评分</h2>
        <span className="hint">agent 不可用时可人工提交 L2 结论</span>
      </header>

      {checks.length > 1 ? (
        <select
          aria-label="选择检查项"
          value={current.checkId}
          onChange={(e) => setActive(e.target.value)}
        >
          {checks.map((c) => (
            <option key={c.checkId} value={c.checkId}>
              {c.title}（{c.checkId}）{submitted[c.checkId] ? " · 已提交" : ""}
            </option>
          ))}
        </select>
      ) : null}

      <p className="hint">
        {current.title}（{current.checkId}）{done ? ` · 已提交：${done}` : ""}
      </p>

      {current.paths.length > 0 ? (
        <ul className="vf__evidence">
          {current.paths.map((p) => (
            <li key={p}>
              <code>{p}</code>
            </li>
          ))}
        </ul>
      ) : null}

      <div className="vf__dims">
        {DEFAULT_DIMENSIONS.map((d) => (
          <label key={d}>
            <span>{d}</span>
            <select
              aria-label={d}
              value={scores[d] ?? 3}
              onChange={(e) => setScores((prev) => ({ ...prev, [d]: Number(e.target.value) }))}
            >
              {SCORE_LABELS.map((label, i) => (
                <option key={i} value={i}>
                  {label}
                </option>
              ))}
            </select>
          </label>
        ))}
      </div>

      <div className="vf__anomaly">
        <label>
          <input type="checkbox" checked={p0} onChange={(e) => setP0(e.target.checked)} />
          存在必须修的问题（P0）
        </label>
        <textarea
          aria-label="问题描述"
          rows={2}
          value={note}
          onChange={(e) => setNote(e.target.value)}
          placeholder="描述看到的问题（可留空）"
        />
      </div>

      <footer className="vf__actions">
        <span className={"pill " + (verdict === "pass" ? "pill--ok" : "pill--bad")}>
          引擎判定：{verdict === "pass" ? "通过" : "不通过"}
        </span>
        <button
          type="button"
          disabled={busy}
          onClick={() => onSubmit(current.checkId, scores, anomalies)}
        >
          提交评分卡
        </button>
      </footer>
    </section>
  );
}
