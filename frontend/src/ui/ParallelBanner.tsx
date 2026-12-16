import type { ConvItem } from "./conversation";
import type { Stage, StageStatus } from "../bridge/protocol";
import { STAGE_STATUS_ICON, STAGE_STATUS_LABEL, STAGE_STATUS_TONE } from "../bridge/protocol";

export interface RunningStageCard {
  stage: Stage;
  /** 最近一条对话内容（截断），让用户知道另一条线在干什么。 */
  lastLine: string;
  /** 自上次查看以来新增的事件数。 */
  unread: number;
}

export interface ParallelBannerProps {
  /** 除当前选中阶段外，仍在运行的阶段。 */
  others: RunningStageCard[];
  onSelect: (stageId: number) => void;
}

/**
 * 并行提示条（docs/05 §4.1 的"可并行提示"与"未读计数"）。
 *
 * 主工作区一次只显示一个阶段的对话流，并行时必须让用户知道
 * "另一条线还在跑、跑到哪了、有多少新内容没看"。
 */
export function ParallelBanner({ others, onSelect }: ParallelBannerProps) {
  if (others.length === 0) return null;

  return (
    <div className="parallel" role="status" aria-label="并行运行中的阶段">
      <span className="parallel__label">并行中</span>
      {others.map(({ stage, lastLine, unread }) => (
        <button
          key={stage.id}
          type="button"
          className="parallel__item"
          data-tone={STAGE_STATUS_TONE[stage.status as StageStatus]}
          onClick={() => onSelect(stage.id)}
          title={lastLine || STAGE_STATUS_LABEL[stage.status]}
        >
          <span aria-hidden>{STAGE_STATUS_ICON[stage.status as StageStatus]}</span>
          <span className="parallel__name">
            {stage.id} {stage.name}
          </span>
          <span className="parallel__state">{STAGE_STATUS_LABEL[stage.status]}</span>
          {unread > 0 ? <span className="parallel__unread">{unread}</span> : null}
        </button>
      ))}
    </div>
  );
}

// —— 纯推导（可单测）——

/** 从阶段列表里挑出"除当前之外仍在运行/审查中的阶段"。 */
export function pickParallelStages(stages: Stage[], current: number): Stage[] {
  return stages
    .filter((s) => s.id !== current && (s.status === "running" || s.status === "reviewing"))
    .sort((a, b) => a.id - b.id);
}

/** 取最后一条可读的对话内容（消息优先，其次工具/思考），截断到 n 字。 */
export function lastLineOf(items: ConvItem[] | undefined, n = 40): string {
  if (!items || items.length === 0) return "";
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i];
    if (!it) continue;
    if (it.kind === "message" && it.text.trim()) {
      return clip(it.text, n);
    }
  }
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i];
    if (!it) continue;
    if (it.kind === "tool") return clip(`工具：${it.title}`, n);
    if (it.kind === "thought" && it.text.trim()) return clip(`思考：${it.text}`, n);
  }
  return "";
}

function clip(s: string, n: number): string {
  const t = s.replace(/\s+/g, " ").trim();
  return t.length > n ? t.slice(0, n) + "…" : t;
}

/**
 * 计算各阶段的未读事件数：除当前阶段外，记录自上次查看后累积的条目数。
 *
 * 入参是"各阶段条目总数"与"上次查看时的快照"，返回增量（不小于 0）。
 */
export function unreadCounts(
  totals: Record<number, number>,
  seen: Record<number, number>,
  current: number,
): Record<number, number> {
  const out: Record<number, number> = {};
  for (const key of Object.keys(totals)) {
    const id = Number(key);
    if (id === current) continue;
    out[id] = Math.max(0, (totals[id] ?? 0) - (seen[id] ?? 0));
  }
  return out;
}
