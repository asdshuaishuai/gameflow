import { useState } from "react";
import type { PermissionPayload } from "../bridge/protocol";
import type { ConvItem, OrchestrationAction } from "./conversation";
import { itemKey } from "./conversation";

export interface ConversationViewProps {
  items: ConvItem[];
  running: boolean;
  permission?: PermissionPayload | null;
  busy: boolean;
  error?: string;
  onSend: (text: string) => void;
  onCancel: () => void;
  onPermission: (optionId?: string) => void;
  /** 编排卡片上的就地动作（诊断 / 去签署 / 带意见返修）。 */
  onAction?: (action: OrchestrationAction) => void;
}

/**
 * 对话流（docs/05 §4.2）：agent 消息 / 思考 / 工具调用 + 权限卡 + 输入区。
 *
 * 只负责展示与收集输入；能否发送、何时打断由上层决定。
 */
export function ConversationView({
  items,
  running,
  permission,
  busy,
  error,
  onSend,
  onCancel,
  onPermission,
  onAction,
}: ConversationViewProps) {
  const [draft, setDraft] = useState("");

  const submit = () => {
    const text = draft.trim();
    if (!text || busy) return;
    onSend(text);
    setDraft("");
  };

  return (
    <section className="panel conversation" aria-label="对话流">
      <header className="conversation__head">
        <h2>对话流</h2>
        {running ? (
          <span className="pill pill--ok" aria-live="polite">
            运行中…
          </span>
        ) : (
          <span className="pill pill--muted">空闲</span>
        )}
      </header>

      {error ? <p className="notice notice--error">{error}</p> : null}

      <ol className="conversation__items">
        {items.length === 0 ? (
          <li className="hint">还没有对话。输入一句话开始这个阶段。</li>
        ) : null}
        {items.map((item, i) => (
          <li key={itemKey(item, i)} className={"conv conv--" + item.kind}>
            {item.kind === "message" ? (
              <p>{item.text}</p>
            ) : item.kind === "thought" ? (
              <details>
                <summary>思考</summary>
                <p>{item.text}</p>
              </details>
            ) : item.kind === "tool" ? (
              <p>
                <span className="badge">工具</span> {item.title}
                {item.status ? <span className="hint"> · {item.status}</span> : null}
              </p>
            ) : item.kind === "plan" ? (
              <div>
                <span className="badge">计划</span>
                <ol className="plan">
                  {item.entries.map((e, j) => (
                    <li key={j}>{e}</li>
                  ))}
                </ol>
              </div>
            ) : item.kind === "orchestration" ? (
              // 编排卡片：引擎事件内联进对话流（docs/05 §4.2.1）。
              // 带 tone 着色，且有明细折叠——门禁/审查的逐项结果默认收起，
              // 避免长会话被几十行检查项淹没。
              <div className={"orch orch--" + item.tone}>
                <div className="orch__head">
                  <span className="orch__stage">{item.stage}</span>
                  <span className="orch__title">{item.title}</span>
                  <span className="orch__summary">{item.summary}</span>
                </div>
                {item.details && item.details.length > 0 ? (
                  <details className="orch__details">
                    <summary>{item.details.length} 项明细</summary>
                    <ul>
                      {item.details.map((d, j) => (
                        <li key={j}>{d}</li>
                      ))}
                    </ul>
                  </details>
                ) : null}
                {item.actions && item.actions.length > 0 && onAction ? (
                  <div className="orch__actions">
                    {item.actions.map((a) => (
                      <button
                        key={a.id}
                        type="button"
                        className={a.danger ? "orch__action orch__action--danger" : "orch__action"}
                        onClick={() => onAction(a)}
                        disabled={busy}
                      >
                        {a.label}
                      </button>
                    ))}
                  </div>
                ) : null}
              </div>
            ) : item.kind === "notice" ? (
              <p className="notice">{item.text}</p>
            ) : (
              <p className="hint">{item.text}</p>
            )}
          </li>
        ))}
      </ol>

      {permission ? (
        <div className="permission" role="group" aria-label="权限请求">
          <p className="permission__title">
            ✋ {permission.title || "需要你的授权"}
            <span className="hint"> · 无回应/超时按拒绝处理</span>
          </p>
          {permission.toolCall ? (
            <p className="permission__tool">
              <code>{permission.toolCall.title || permission.toolCall.id}</code>
              {permission.toolCall.kind ? (
                <span className="hint"> · {permission.toolCall.kind}</span>
              ) : null}
            </p>
          ) : null}
          <div className="permission__actions">
            {permission.options.map((opt) => (
              <button
                key={opt.id}
                type="button"
                // 危险动作（本会话允许）按 docs/05 §5.3 不给"总是允许"的轻量入口提示
                onClick={() => onPermission(opt.id)}
                disabled={busy}
              >
                {opt.name || opt.kind}
              </button>
            ))}
            <button
              type="button"
              className="permission__reject"
              onClick={() => onPermission(undefined)}
              disabled={busy}
            >
              拒绝
            </button>
          </div>
        </div>
      ) : null}

      <footer className="conversation__input">
        <textarea
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              submit();
            }
          }}
          placeholder="给 agent 补充要求…（Enter 发送，Shift+Enter 换行）"
          rows={2}
          aria-label="输入"
        />
        <div className="conversation__buttons">
          <button type="button" onClick={submit} disabled={busy || draft.trim() === ""}>
            发送
          </button>
          <button type="button" onClick={onCancel} disabled={!running || busy}>
            立即打断
          </button>
        </div>
      </footer>
    </section>
  );
}
