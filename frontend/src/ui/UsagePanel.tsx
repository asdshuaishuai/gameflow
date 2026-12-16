import type { StageUsage, UsageSummary } from "../bridge/protocol";

export interface UsagePanelProps {
  summary: UsageSummary | null;
  loading: boolean;
  error?: string;
  onRefresh: () => void;
}

/** 千分位；0 显示为 "—"（区分"没有用量"与"用量为 0"）。 */
export function fmtTokens(n: number): string {
  if (!n) return "—";
  return n.toLocaleString("en-US");
}

/** 美元金额；null（agent 未上报）显示为 "—"，不显示 $0.00 以免误导。 */
export function fmtCost(n: number | null | undefined): string {
  if (n === null || n === undefined) return "—";
  if (n === 0) return "$0";
  return `$${n.toFixed(n < 0.01 ? 4 : 2)}`;
}

/**
 * 只保留有用量的阶段（没有用量的行没有信息量）。
 *
 * 必须容忍 null：Core 还没初始化项目时 `usage/summary` 返回 `stages: null`。
 * 早期实现对 null 直接 `.filter()`，导致**整个应用白屏**（React 根渲染抛错），
 * 而且浏览器只报一句压缩后的 "Cannot read properties of null"，极难定位。
 * 实测于第 119 轮首次用 Electron 打开真实 Core 时暴露。
 */
export function activeStages(stages: StageUsage[] | null | undefined): StageUsage[] {
  if (!Array.isArray(stages)) return [];
  return stages.filter((s) => s.inputTokens > 0 || s.outputTokens > 0 || s.costUsd != null);
}

/**
 * 成本与用量面板（docs/00 N6）。
 *
 * 数据全部来自 agent 上报（PromptResponse.usage 与 usage_update.cost），
 * 不做估算：agent 没报就显示 "—"。
 */
export function UsagePanel({ summary, loading, error, onRefresh }: UsagePanelProps) {
  const rows = summary ? activeStages(summary.stages) : [];

  return (
    <section className="panel" aria-label="用量与成本">
      <header className="usage__head">
        <h2>用量与成本</h2>
        <button type="button" onClick={onRefresh} disabled={loading}>
          {loading ? "刷新中…" : "刷新"}
        </button>
      </header>

      {error ? <p className="notice notice--error">{error}</p> : null}

      {!summary ? (
        <p className="hint">还没有用量数据。跑一个阶段后这里会显示 token 与费用。</p>
      ) : rows.length === 0 ? (
        <p className="hint">当前 agent 尚未上报用量（不估算、不编造数字）。</p>
      ) : (
        <>
          <table className="usage">
            <thead>
              <tr>
                <th>阶段</th>
                <th>输入</th>
                <th>输出</th>
                <th>费用</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((s) => (
                <tr key={s.stage}>
                  <td>
                    {s.stage} {s.name ?? ""}
                  </td>
                  <td className="numeric">{fmtTokens(s.inputTokens)}</td>
                  <td className="numeric">{fmtTokens(s.outputTokens)}</td>
                  <td className="numeric">{fmtCost(s.costUsd)}</td>
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr>
                <td>合计</td>
                <td className="numeric">{fmtTokens(summary.total.inputTokens)}</td>
                <td className="numeric">{fmtTokens(summary.total.outputTokens)}</td>
                <td className="numeric">{fmtCost(summary.total.costUsd)}</td>
              </tr>
            </tfoot>
          </table>
        </>
      )}
    </section>
  );
}
