export interface Finding {
  code: string;
  severity: "blocker" | "warning" | "info";
  summary: string;
  detail?: string;
  nextAction?: string;
}

export interface StageDiagnosis {
  stage: number;
  name: string;
  status: string;
  blocked: boolean;
  findings: Finding[];
  nextStep?: string;
}

export interface DiagnosisPanelProps {
  report: StageDiagnosis | Record<string, never> | null;
  loading?: boolean;
  error?: string;
  onRefresh?: () => void;
}

const SEVERITY_LABEL: Record<Finding["severity"], string> = {
  blocker: "阻塞",
  warning: "注意",
  info: "信息",
};

/** 按严重程度排序：blocker → warning → info（与后端一致）。 */
export function sortFindings(findings: Finding[]): Finding[] {
  const order: Record<Finding["severity"], number> = { blocker: 0, warning: 1, info: 2 };
  return [...findings].sort((a, b) => {
    if (order[a.severity] !== order[b.severity]) return order[a.severity] - order[b.severity];
    return a.code.localeCompare(b.code);
  });
}

/** 统计各严重程度的数量。 */
export function countBySeverity(findings: Finding[]): Record<Finding["severity"], number> {
  const out = { blocker: 0, warning: 0, info: 0 };
  for (const f of findings) out[f.severity]++;
  return out;
}

/**
 * 阶段诊断面板。
 *
 * 回答运维最常问的问题："这个阶段为什么动不了？"
 * 一次列出全部阻塞原因，每条带可执行的下一步——不需要在五个子系统之间来回翻。
 */
export function DiagnosisPanel({ report, loading, error, onRefresh }: DiagnosisPanelProps) {
  if (!report || !("findings" in report)) {
    return (
      <section className="panel" aria-label="阶段诊断">
        <header className="dp__head">
          <h2>阶段诊断</h2>
          {onRefresh ? (
            <button type="button" onClick={onRefresh} disabled={loading}>
              诊断
            </button>
          ) : null}
        </header>
        <p className="hint">{loading ? "诊断中…" : "点击「诊断」查看该阶段卡在哪里。"}</p>
        {error ? <p className="notice notice--error">{error}</p> : null}
      </section>
    );
  }

  const findings = sortFindings(report.findings ?? []);
  const counts = countBySeverity(findings);

  return (
    <section className="panel" aria-label="阶段诊断">
      <header className="dp__head">
        <h2>阶段诊断</h2>
        <span className={"pill " + (report.blocked ? "pill--bad" : "pill--ok")}>
          {report.blocked ? "阻塞中" : "可推进"}
        </span>
        <span className="hint">
          {report.stage} {report.name} · {report.status}
        </span>
        {onRefresh ? (
          <button type="button" onClick={onRefresh} disabled={loading}>
            重新诊断
          </button>
        ) : null}
      </header>

      {error ? <p className="notice notice--error">{error}</p> : null}

      {report.blocked && report.nextStep ? (
        <p className="dp__next">
          <strong>下一步：</strong>
          {report.nextStep}
        </p>
      ) : null}

      {counts.blocker + counts.warning + counts.info === 0 ? (
        <p className="hint">没有问题，阶段可正常推进。</p>
      ) : (
        <ul className="dp__list">
          {findings.map((f) => (
            <li key={f.code} className={"dp__item dp__item--" + f.severity}>
              <span className="badge">{SEVERITY_LABEL[f.severity]}</span>
              <span className="dp__summary">{f.summary}</span>
              <code className="dp__code">{f.code}</code>
              {f.detail ? <p className="hint">{f.detail}</p> : null}
              {f.nextAction ? <p className="dp__action">→ {f.nextAction}</p> : null}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
