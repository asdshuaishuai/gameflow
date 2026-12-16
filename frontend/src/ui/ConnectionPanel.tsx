import type { AgentState } from "../bridge/protocol";
import { CAPABILITY_ROWS } from "../bridge/protocol";

export interface ConnectionPanelProps {
  agents: AgentState[];
  connected: boolean;
  busy: boolean;
  error?: string;
  onConnect: () => void;
  onDisconnect: (id: string) => void;
}

/**
 * 连接面板（M0 最小版）：添加 agent → initialize → 展示能力矩阵。
 * 能力位缺失时按 docs/02 §3.3 D2 的降级表给出影响说明。
 */
export function ConnectionPanel({
  agents,
  connected,
  busy,
  error,
  onConnect,
  onDisconnect,
}: ConnectionPanelProps) {
  return (
    <section className="panel" aria-label="Agent 连接">
      <header className="panel__header">
        <h2>Agent 连接</h2>
        <span className={connected ? "dot dot--ok" : "dot dot--off"} aria-label={connected ? "核心已连接" : "核心未连接"} />
      </header>

      {error ? <p className="notice notice--error">{error}</p> : null}

      <div className="panel__actions">
        <button type="button" onClick={onConnect} disabled={busy || !connected}>
          {busy ? "连接中…" : "连接 mock agent"}
        </button>
        {!connected ? <span className="hint">核心未连接：请从桌面壳启动</span> : null}
      </div>

      {agents.length === 0 ? (
        <p className="hint">还没有连接任何 agent。GameFlow 不内置 agent，只接入你本机已安装的 ACP agent。</p>
      ) : (
        <ul className="agents">
          {agents.map((a) => (
            <li key={a.id} className="agent">
              <div className="agent__head">
                <strong>{a.info.name || a.id}</strong>
                <span className="agent__version">{a.info.version}</span>
                <button type="button" onClick={() => onDisconnect(a.id)} disabled={busy}>
                  断开
                </button>
              </div>
              <table className="caps">
                <caption>能力矩阵</caption>
                <tbody>
                  {CAPABILITY_ROWS.map((row) => {
                    const ok = Boolean(a.capabilities[row.key]);
                    return (
                      <tr key={row.key} className={ok ? "caps__row" : "caps__row caps__row--off"}>
                        <td className="caps__mark" title={ok ? "支持" : row.impact}>
                          {ok ? "✓" : "✗"}
                        </td>
                        <td>{row.label}</td>
                        <td className="caps__impact">{ok ? "" : row.impact}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
