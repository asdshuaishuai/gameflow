import { useMemo, useState } from "react";
import type { GateReport, ReviewReport, SignoffLedger, Stage } from "../bridge/protocol";
import { STAGE_STATUS_LABEL } from "../bridge/protocol";

export interface EvidenceCardProps {
  stage: Stage;
  gate?: GateReport | null;
  review?: ReviewReport | null;
  ledger?: SignoffLedger | null;
  busy: boolean;
  error?: string;
  onRunGate: () => void;
  onSign: (acknowledgedWarnings: string[]) => void;
  onRequestReview?: () => void;
  /** 带意见让 agent 修改（docs/05 §5.5）。 */
  onRevise?: (comment: string) => void;
}

export interface CanSignCheck {
  label: string;
  ok: boolean;
}

/** 与 docs/03 §3.6 的 canSign 五条件一一对应；UI 只做展示，真正的判定在引擎。 */
export function canSignChecks(stage: Stage, gate?: GateReport | null, review?: ReviewReport | null): CanSignCheck[] {
  const gateOverall = gate?.overall ?? stage.currentGate?.overall ?? "";
  const reviewVerdict = review?.verdict ?? stage.currentReview?.verdict ?? "";
  return [
    { label: "阶段处于待签署", ok: stage.status === "signable" },
    { label: "门禁通过（L0–L2）", ok: gateOverall === "pass" },
    { label: "审查通过", ok: reviewVerdict === "pass" },
    { label: "上游无变更（非 stale）", ok: !stage.flags.stale },
    { label: "已逐条确认审查警告", ok: true }, // 由下方勾选控制
  ];
}

/** 审查警告：来自最近一次审查报告（P1/P2 与低分维度）。 */
export function reviewWarnings(review?: ReviewReport | null): string[] {
  return review?.warnings ?? [];
}

export function EvidenceCard({
  stage,
  gate,
  review,
  ledger,
  busy,
  error,
  onRunGate,
  onSign,
  onRequestReview,
  onRevise,
}: EvidenceCardProps) {
  const warnings = reviewWarnings(review);
  const [acked, setAcked] = useState<Record<string, boolean>>({});
  const [reviseDraft, setReviseDraft] = useState("");

  const checks = useMemo(() => {
    const base = canSignChecks(stage, gate, review);
    return base.map((c) =>
      c.label === "已逐条确认审查警告"
        ? { ...c, ok: warnings.every((w) => acked[w]) }
        : c,
    );
  }, [stage, gate, review, warnings, acked]);

  const canSign = checks.every((c) => c.ok);
  const gateLayers: Array<[string, string | undefined]> = [
    ["L0", gate?.layers["L0"]?.status],
    ["L1", gate?.layers["L1"]?.status],
    ["L2", gate?.layers["L2"]?.status],
  ];

  const tone = (status?: string) => {
    switch (status) {
      case "pass":
        return "ok";
      case "fail":
        return "bad";
      case "error":
        return "bad";
      case "not_applicable":
        return "muted";
      default:
        return "muted";
    }
  };

  return (
    <aside className="evidence" aria-label="证据卡">
      <header className="evidence__head">
        <div>
          <strong>
            阶段 {stage.id} · {stage.name}
          </strong>
          <span className="evidence__rev">第 {stage.revision} 版</span>
        </div>
        <span className="evidence__status">{STAGE_STATUS_LABEL[stage.status]}</span>
      </header>

      {error ? <p className="notice notice--error">{error}</p> : null}

      <section className="evidence__block">
        <h3>门禁</h3>
        {gate ? (
          <>
            <div className="evidence__layers">
              {gateLayers.map(([name, status]) => (
                <span key={name} className={"pill pill--" + tone(status)}>
                  {name} {statusText(status)}
                </span>
              ))}
              <span className={"pill pill--" + (gate.overall === "pass" ? "ok" : "bad")}>
                总判定 {gate.overall}
              </span>
            </div>
            {["L0", "L1"].map((layer) => {
              const l = gate.layers[layer];
              if (!l?.checks?.length) return null;
              return (
                <ul key={layer} className="checks">
                  {l.checks.map((c) => (
                    <li key={c.checkId} className={"check check--" + tone(c.status)}>
                      <span className="check__mark" aria-hidden>
                        {c.status === "pass" ? "✓" : c.status === "fail" ? "✗" : "!"}
                      </span>
                      <span className="check__title">{c.title || c.checkId}</span>
                      <span className="check__detail">{c.detail}</span>
                      {c.severity === "warning" && c.status === "fail" ? (
                        <span className="badge badge--warn">warning</span>
                      ) : null}
                      {/* docs/05 §6：任何一条 blocking 检查都能点开看到它的证据
                          （文件 / 指标 / 截图 / 轨迹），不允许只有"通过"两个字。
                          后端一直产出 evidence，但这里此前只渲染 detail——证据卡的核心价值就丢了。 */}
                      {c.evidence?.length ? (
                        <details className="check__evidence">
                          <summary>证据（{c.evidence.length}）</summary>
                          <ul>
                            {c.evidence.map((ev, i) => (
                              <li key={i}>
                                <span className="check__evkind">{ev.kind}</span>
                                <span className="check__evlabel">{ev.label}</span>
                                {ev.path ? (
                                  <code className="check__evpath">{ev.path}</code>
                                ) : ev.value !== undefined ? (
                                  <code className="check__evvalue">{String(ev.value)}</code>
                                ) : null}
                              </li>
                            ))}
                          </ul>
                        </details>
                      ) : null}
                    </li>
                  ))}
                </ul>
              );
            })}
            {gate.blocking.length > 0 ? (
              <p className="evidence__blocking">未通过：{gate.blocking.join("、")}</p>
            ) : null}
          </>
        ) : (
          <p className="hint">尚未运行门禁。点击“运行门禁”生成 L0/L1 报告。</p>
        )}
      </section>

      <section className="evidence__block">
        <h3>审查</h3>
        {review ? (
          <>
            <p className="evidence__verdict">
              第 {review.round} 轮 · <strong>{review.verdict === "pass" ? "PASS" : "FAIL"}</strong>
            </p>
            <ul className="dims">
              {Object.entries(review.dimensions).map(([name, score]) => (
                <li key={name}>
                  <span>{name}</span>
                  <span className="dims__dots" aria-label={score.score + "/3"}>
                    {"●".repeat(score.score)}
                    {"○".repeat(Math.max(0, 3 - score.score))}
                  </span>
                </li>
              ))}
            </ul>
            {review.issues.length > 0 ? (
              <>
                <ul className="issues">
                  {review.issues.map((is) => (
                    <li key={is.id} className={"issue issue--" + is.severity.toLowerCase()}>
                      <span className="badge">{is.severity}</span> {is.title}
                    </li>
                  ))}
                </ul>
                {onRevise ? (
                  <div className="revise">
                    <textarea
                      value={reviseDraft}
                      onChange={(e) => setReviseDraft(e.target.value)}
                      placeholder="补充你的意见（可留空；审查问题会自动附上）"
                      rows={2}
                      aria-label="修改意见"
                    />
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => {
                        onRevise(reviseDraft.trim());
                        setReviseDraft("");
                      }}
                    >
                      按这些意见让 agent 修改
                    </button>
                  </div>
                ) : null}
              </>
            ) : null}
          </>
        ) : stage.status === "reviewing" && onRequestReview ? (
          <div>
            <p className="hint">阶段已通过门禁，等待独立审查会话提交报告。</p>
            <button type="button" onClick={onRequestReview} disabled={busy}>
              发起审查
            </button>
          </div>
        ) : (
          <p className="hint">还没有审查报告（由独立审查会话提交）。</p>
        )}
      </section>

      {warnings.length > 0 ? (
        <section className="evidence__block">
          <h3>需要你确认的警告</h3>
          <ul className="ack">
            {warnings.map((w) => (
              <li key={w}>
                <label>
                  <input
                    type="checkbox"
                    checked={Boolean(acked[w])}
                    onChange={(e) => setAcked((prev) => ({ ...prev, [w]: e.target.checked }))}
                  />
                  {w}
                </label>
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      <section className="evidence__block">
        <h3>签署</h3>
        {ledger?.signoffRequest ? (
          <div className="signoff-request">
            <p>
              <span className="badge badge--human">agent 请求签署</span>{" "}
              {ledger.signoffRequest.summary || "产出已就绪"}
            </p>
            <p className="hint">
              请求时间 {ledger.signoffRequest.at}
              {ledger.signoffRequest.gateRevision
                ? ` · 基于 gateRevision ${ledger.signoffRequest.gateRevision}`
                : ""}
              —— 签署仍是你的动作，请先核对上方证据。
            </p>
          </div>
        ) : null}
        {stage.signoff ? (
          <p className="evidence__signed">
            ✓ 已签署 · gateRevision {stage.signoff.gateRevision} · baseline{" "}
            <code>{stage.signoff.baselineHash.slice(0, 16)}…</code>
          </p>
        ) : (
          <ul className="canSign">
            {checks.map((c) => (
              <li key={c.label} className={c.ok ? "canSign--ok" : "canSign--no"}>
                <span aria-hidden>{c.ok ? "✓" : "✗"}</span> {c.label}
              </li>
            ))}
          </ul>
        )}
        {/* records 可能是 null（阶段还没签署时 Core 返回 null 而非 []）。
            早期直接 ledger.records.length → 整个界面白屏。 */}
        {(ledger?.records ?? []).length > 0 ? (
          <p className="hint">
            账本 {(ledger?.records ?? []).length} 条记录 · 当前{ledger?.effective ? "有效" : "无效"}
          </p>
        ) : null}
      </section>

      <footer className="evidence__actions">
        <button type="button" onClick={onRunGate} disabled={busy}>
          运行门禁
        </button>
        {onRevise && !stage.signoff && (stage.status === "signable" || stage.flags.needsHuman) ? (
          <button
            type="button"
            onClick={() => {
              onRevise(reviseDraft.trim());
              setReviseDraft("");
            }}
            disabled={busy}
          >
            带意见修改
          </button>
        ) : null}
        <button
          type="button"
          onClick={() => onSign(warnings)}
          disabled={busy || !canSign || Boolean(stage.signoff)}
          title={canSign ? "签署会绑定当前 gateRevision 与 baselineHash" : "条件未满足，不能签署"}
        >
          签署
        </button>
      </footer>
    </aside>
  );
}

function statusText(status?: string): string {
  switch (status) {
    case "pass":
      return "✓";
    case "fail":
      return "✗";
    case "error":
      return "!";
    case "skipped":
      return "跳过";
    case "not_applicable":
      return "—";
    case "pending":
      return "待定";
    default:
      return "…";
  }
}
