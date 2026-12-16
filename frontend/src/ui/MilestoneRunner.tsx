import { useMemo, useState } from "react";
import type { Stage, UsageSummary } from "../bridge/protocol";
import { STAGES } from "../bridge/protocol";

/**
 * "运行到里程碑"浮层（docs/05 §5.2）。
 *
 * 旧原型最大的问题之一是"执行全流水线"紧挨刷新按钮，误触即十阶段连跑，
 * 而且不给范围、不给并行说明、不给停下条件、不给用量预估。
 * 这里把四件事都摊开，让人在按下之前就知道会发生什么。
 *
 * 浮层本身不是 Modal 对话框（docs/05 I9）——它是一个覆盖式面板，
 * Esc 或点遮罩关闭，不锁焦点、不阻断其它交互。
 */
export interface MilestoneRunnerProps {
  open: boolean;
  stages: Stage[];
  /** 默认目标阶段 */
  defaultTarget: number;
  usage?: UsageSummary | null;
  busy: boolean;
  onClose: () => void;
  onRun: (input: { targetStage: number; maxCostUsd?: number }) => void;
}

const STAGE_NAMES: Record<number, string> = Object.fromEntries(
  STAGES.map((s) => [s.id, s.name]),
);

/** 与后端 internal/graph 一致的硬依赖（用于推导"将执行哪些阶段"）。 */
const HARD_DEPS: Record<number, number[]> = {
  1: [], 2: [1], 3: [2], 4: [3], 5: [4], 6: [3], 7: [6], 8: [7], 9: [5, 8], 10: [9],
};

/** 并行组（docs/03 §7.3）：{4,6} 与 {7,8,9} 内可同时跑（受硬依赖约束）。 */
export const PARALLEL_GROUPS: number[][] = [[4, 6], [7, 8, 9]];

/** 推导"运行到 target 会涉及哪些阶段"：目标之前所有尚未签署的阶段。 */
export function planStages(stages: Stage[], target: number): number[] {
  const byId = new Map(stages.map((s) => [s.id, s]));
  const out: number[] = [];
  for (let i = 1; i <= target; i++) {
    const st = byId.get(i);
    if (!st || st.status !== "signed") out.push(i);
  }
  return out;
}

/** 报告某阶段在计划中是否有可并行的同伴。 */
export function parallelPeer(plan: number[], stage: number): number | null {
  for (const g of PARALLEL_GROUPS) {
    if (!g.includes(stage)) continue;
    const peer = g.find((x) => x !== stage && plan.includes(x));
    // 有硬依赖关系时不算并行（如 8 依赖 7）
    if (peer == null) continue;
    const depends = HARD_DEPS[stage]?.includes(peer) || HARD_DEPS[peer]?.includes(stage);
    if (!depends) return peer;
  }
  return null;
}

export function MilestoneRunner({
  open,
  stages,
  defaultTarget,
  usage,
  busy,
  onClose,
  onRun,
}: MilestoneRunnerProps) {
  const [target, setTarget] = useState(defaultTarget);
  const [costCap, setCostCap] = useState("");

  const plan = useMemo(() => planStages(stages, target), [stages, target]);
  const totalCost = usage?.total?.costUsd ?? null;

  if (!open) return null;

  const cap = Number(costCap);
  const willRun = plan.length > 0;

  return (
    <div className="msrunner__overlay" role="dialog" aria-label="运行到里程碑" aria-modal="false">
      <div className="msrunner">
        <header className="msrunner__head">
          <h2>▶ 运行到阶段 {target}</h2>
          <button type="button" className="msrunner__close" onClick={onClose} aria-label="关闭">
            ×
          </button>
        </header>

        <label className="msrunner__target">
          目标阶段
          <select value={target} onChange={(e) => setTarget(Number(e.target.value))}>
            {[1, 2, 3, 4, 5, 6, 7, 8, 9, 10].map((id) => (
              <option key={id} value={id}>
                {id} · {STAGE_NAMES[id]}
              </option>
            ))}
          </select>
        </label>

        <section className="msrunner__section">
          <h3>将依次执行</h3>
          {willRun ? (
            <ol className="msrunner__plan">
              {plan.map((id) => {
                const peer = parallelPeer(plan, id);
                return (
                  <li key={id}>
                    <span className="msrunner__id">{id}</span>
                    <span className="msrunner__name">{STAGE_NAMES[id]}</span>
                    {peer != null ? (
                      <span className="msrunner__parallel">⤓ 可与 {peer} 并行</span>
                    ) : null}
                  </li>
                );
              })}
            </ol>
          ) : (
            <p className="hint">目标之前的所有阶段都已签署，没有需要执行的阶段。</p>
          )}
        </section>

        <section className="msrunner__section">
          <h3>遇到以下情况会停下等你</h3>
          <ul className="msrunner__stops">
            <li>权限请求 / 澄清请求</li>
            <li>审查轮次耗尽（需人工裁决）</li>
            <li>阶段签署（每签完一个等你确认下一步）</li>
            <li>门禁失败或无法判定</li>
          </ul>
        </section>

        <section className="msrunner__section">
          <h3>用量</h3>
          <div className="msrunner__cost">
            <span>
              {totalCost != null ? `已花费 $${totalCost.toFixed(3)}` : "暂无历史用量"}
            </span>
            <label>
              费用上限（USD，可选）
              <input
                type="text"
                inputMode="decimal"
                placeholder="不限制"
                value={costCap}
                onChange={(e) => setCostCap(e.target.value)}
              />
            </label>
          </div>
          {totalCost == null ? (
            <p className="hint">首次运行没有历史数据，无法预估；建议设一个费用上限。</p>
          ) : null}
        </section>

        <footer className="msrunner__actions">
          <button type="button" onClick={onClose}>
            取消
          </button>
          <button
            type="button"
            className="primary"
            disabled={busy || !willRun}
            onClick={() => onRun({ targetStage: target, maxCostUsd: cap > 0 ? cap : undefined })}
          >
            开始运行
          </button>
        </footer>
      </div>
    </div>
  );
}
