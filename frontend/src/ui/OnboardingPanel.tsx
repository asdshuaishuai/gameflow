/**
 * 首次使用向导（docs/05 §10，精简版）。
 *
 * 一条铁律要在第一屏说清：**GameFlow 不提供 agent 运行时**——不自带模型、
 * 不管理登录。它编排的是你本机已装的 ACP 兼容 coding agent。否则用户会
 * 一直等一个永远不会出现的"内置助手"。
 *
 * 三步：① 认识定位 → ② 初始化项目 → ③ 连接 agent。每步的完成态可见，
 * 用户可以跳着做（状态栏/顶栏已有对应入口）。
 */
export interface OnboardingPanelProps {
  connected: boolean;
  hasProject: boolean;
  hasAgent: boolean;
  agentToolsReady: boolean;
  agentToolsHint?: string;
  busy: boolean;
  onInitProject: () => void;
  onConnectAgent: () => void;
}

export function OnboardingPanel({
  connected,
  hasProject,
  hasAgent,
  agentToolsReady,
  agentToolsHint,
  busy,
  onInitProject,
  onConnectAgent,
}: OnboardingPanelProps) {
  return (
    <section className="panel onboarding" aria-label="开始使用">
      <h2 className="onboarding__title">开始使用 GameFlow</h2>
      <p className="onboarding__lead">
        这是一个<strong>以工作流为核心的游戏生产流水线</strong>：十个阶段，每个阶段由门禁、
        审查与人工签署把关。<strong>它不自带 AI</strong>——你接入本机已安装的 ACP 兼容
        coding agent（Claude Code、Codex、Gemini CLI 等）来产出。
      </p>

      <ol className="onboarding__steps">
        <li className={"onboarding__step " + (connected ? "is-done" : "is-todo")}>
          <span className="onboarding__mark">{connected ? "✓" : "1"}</span>
          <div>
            <strong>核心已连接</strong>
            <p className="hint">
              {connected
                ? "编排器在线，可以初始化项目并接入 agent。"
                : "核心未连接：请从桌面壳启动（或让壳启动 gameflow-core）。"}
            </p>
          </div>
        </li>

        <li className={"onboarding__step " + (hasProject ? "is-done" : "is-todo")}>
          <span className="onboarding__mark">{hasProject ? "✓" : "2"}</span>
          <div>
            <strong>初始化项目</strong>
            <p className="hint">
              创建 gameflow.yaml 与十个阶段文档（已有的不会覆盖，幂等）。
            </p>
            {!hasProject ? (
              <button
                type="button"
                className="primary"
                disabled={busy || !connected}
                onClick={onInitProject}
              >
                初始化项目
              </button>
            ) : null}
          </div>
        </li>

        <li className={"onboarding__step " + (hasAgent ? "is-done" : "is-todo")}>
          <span className="onboarding__mark">{hasAgent ? "✓" : "3"}</span>
          <div>
            <strong>连接 agent</strong>
            <p className="hint">
              agent 负责产出；它通过 MCP 工具读取检查要求、自检门禁、提交审查。
            </p>
            {!hasAgent ? (
              <button type="button" disabled={busy || !connected} onClick={onConnectAgent}>
                连接 mock agent（演示）
              </button>
            ) : null}
            {hasAgent && !agentToolsReady ? (
              <p className="notice notice--error" title={agentToolsHint}>
                ⚠ agent 已连接，但编排工具未就绪（缺少 --tools-bin）：agent 拿不到
                gameflow_* 工具，将无法自检门禁或提交审查。
              </p>
            ) : null}
          </div>
        </li>
      </ol>

      {connected && hasProject && hasAgent && agentToolsReady ? (
        <p className="onboarding__ready">
          ✓ 一切就绪。从左侧阶段 1「立项与类型选择」开始，或按 <kbd>Ctrl</kbd>+<kbd>K</kbd>{" "}
          打开命令面板。
        </p>
      ) : null}
    </section>
  );
}
