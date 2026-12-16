import {
  MILESTONES,
  STAGES,
  STAGE_STATUS_ICON,
  STAGE_STATUS_LABEL,
  STAGE_STATUS_TONE,
  type Stage,
  type StageStatus,
} from "../bridge/protocol";

export interface StageRow {
  id: number;
  name: string;
  status: StageStatus;
  paused: boolean;
  stale: boolean;
  needsHuman: boolean;
  locked: boolean;
  lockReason: string;
}

export interface StageNavProps {
  stages: Stage[];
  selected: number;
  onSelect: (id: number) => void;
  /** 各阶段的未读对话条目数（docs/05 §4.1「未读计数」）。 */
  unread?: Record<number, number>;
  /** 需要用户处理（权限/签署/审查超限）的阶段集合——用琥珀色提示"轮到你了"。 */
  needsAttention?: Set<number> | number[];
}

/**
 * 推导导航行：状态、标记、依赖锁（docs/05 §4.1）。
 *
 * 单独导出便于测试：UI 的所有"推导"都在纯函数里，组件只负责渲染。
 */
export function deriveStageRows(stages: Stage[]): StageRow[] {
  const byID = new Map<number, Stage>();
  for (const s of stages) byID.set(s.id, s);

  const statusOf = (id: number): StageStatus => byID.get(id)?.status ?? "idle";

  return STAGES.map((meta) => {
    const doc = byID.get(meta.id);
    const status = doc?.status ?? "idle";
    const missing = meta.deps.filter((d) => statusOf(d) !== "signed");
    return {
      id: meta.id,
      name: doc?.name || meta.name,
      status,
      paused: Boolean(doc?.flags.paused),
      stale: Boolean(doc?.flags.stale),
      needsHuman: Boolean(doc?.flags.needsHuman),
      locked: missing.length > 0,
      lockReason: missing.length > 0 ? `等待 ${missing.map((d) => "阶段 " + d).join("、")}` : "",
    };
  });
}

export function StageNav({ stages, selected, onSelect, unread, needsAttention }: StageNavProps) {
  const rows = deriveStageRows(stages);
  const byID = new Map(rows.map((r) => [r.id, r]));
  const attentionSet = needsAttention
    ? needsAttention instanceof Set
      ? needsAttention
      : new Set(needsAttention)
    : new Set<number>();

  return (
    <nav className="stagenav" aria-label="阶段导航">
      {MILESTONES.map((ms) => {
        const items = ms.stages.map((id) => byID.get(id)).filter((r): r is StageRow => Boolean(r));
        const signed = items.filter((r) => r.status === "signed").length;
        return (
          <section key={ms.id} className="stagenav__group">
            <header className="stagenav__milestone">
              <span className="stagenav__mid">{ms.id}</span>
              <span className="stagenav__mtitle">{ms.title}</span>
              <span className="stagenav__progress">
                {signed}/{items.length}
              </span>
            </header>
            <ul className="stagenav__list">
              {items.map((row) => {
                const isSel = row.id === selected;
                const icon = row.paused ? "⏸" : STAGE_STATUS_ICON[row.status];
                const unreadN = unread?.[row.id] ?? 0;
                const attention = attentionSet.has(row.id);
                return (
                  <li key={row.id}>
                    <button
                      type="button"
                      className={
                        "stagenav__row" +
                        (isSel ? " stagenav__row--selected" : "") +
                        (row.locked ? " stagenav__row--locked" : "") +
                        (attention ? " stagenav__row--attention" : "")
                      }
                      data-status={row.status}
                      data-tone={STAGE_STATUS_TONE[row.status]}
                      data-attention={attention ? "true" : undefined}
                      aria-current={isSel ? "step" : undefined}
                      onClick={() => onSelect(row.id)}
                      title={row.locked ? row.lockReason : STAGE_STATUS_LABEL[row.status]}
                    >
                      <span className="stagenav__icon" aria-hidden>
                        {icon}
                      </span>
                      <span className="stagenav__id">{row.id}</span>
                      <span className="stagenav__name">{row.name}</span>
                      {row.stale ? (
                        <span className="badge badge--stale" title="上游已变更">
                          ⟳
                        </span>
                      ) : null}
                      {row.needsHuman ? (
                        <span className="badge badge--human" title="需要人工裁决">
                          ⚠
                        </span>
                      ) : null}
                      {row.locked ? (
                        <span className="badge badge--lock" title={row.lockReason}>
                          🔒
                        </span>
                      ) : null}
                      {/* 未读计数：该阶段有新的对话/审查结果而用户还没看（docs/05 §4.1）。
                          与"需处理"分开：未读是"有新东西"，需处理是"轮到你了"。 */}
                      {unreadN > 0 ? (
                        <span
                          className="stagenav__unread"
                          title={`${unreadN} 条未读`}
                          aria-label={`${unreadN} 条未读`}
                        >
                          {unreadN > 99 ? "99+" : unreadN}
                        </span>
                      ) : null}
                      <span className="stagenav__status">{STAGE_STATUS_LABEL[row.status]}</span>
                    </button>
                  </li>
                );
              })}
            </ul>
          </section>
        );
      })}
    </nav>
  );
}
