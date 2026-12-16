import { useMemo, type ReactNode } from "react";

/**
 * 主工作区标签页（docs/05 §3.2）。
 *
 * 规范要求：「画布/导演台/帧动画是**当前阶段主工作区的标签页**，
 * 仅在相关阶段出现」——而不是像旧实现那样把所有面板纵向堆叠、
 * 画布只在有数据时零散出现。
 *
 * 为什么"仅在相关阶段出现"重要：把导演台摆在"立项"阶段只会增加噪音。
 * 但同时要给一个**始终可见**的画布入口——概念板贯穿前期阶段，
 * 用户需要随时能看。（这里选择：始终显示画布标签，但数据为空时给出引导。）
 */
export interface WorkbenchTab {
  id: string;
  label: string;
  /** 小角标（数量 / 状态），可选 */
  badge?: string;
  /** 该标签在此阶段是否可用（不可用时仍显示，但置灰并给出原因） */
  disabledReason?: string;
  render: () => ReactNode;
}

export function WorkbenchTabs({
  tabs,
  active,
  onSelect,
}: {
  tabs: WorkbenchTab[];
  active: string;
  onSelect: (id: string) => void;
}) {
  const current = useMemo(() => tabs.find((t) => t.id === active) ?? tabs[0], [tabs, active]);
  if (!current) return null;

  return (
    <section className="workbench" aria-label="工作区">
      <div className="workbench__tabs" role="tablist" aria-label="工作区视图">
        {tabs.map((t) => {
          const selected = t.id === current.id;
          const disabled = Boolean(t.disabledReason);
          return (
            <button
              key={t.id}
              type="button"
              role="tab"
              aria-selected={selected}
              aria-disabled={disabled}
              title={t.disabledReason ?? undefined}
              className={`workbench__tab${selected ? " is-active" : ""}`}
              onClick={() => {
                if (!disabled) onSelect(t.id);
              }}
            >
              {t.label}
              {t.badge ? <span className="workbench__count">{t.badge}</span> : null}
            </button>
          );
        })}
      </div>
      <div className="workbench__body" role="tabpanel" aria-label={current.label}>
        {current.disabledReason ? (
          <p className="hint">{current.disabledReason}</p>
        ) : (
          current.render()
        )}
      </div>
    </section>
  );
}
