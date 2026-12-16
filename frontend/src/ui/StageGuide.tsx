import type { Stage } from "../bridge/protocol";

/**
 * 阶段引导卡（docs/05 §4.2.3「空状态」）。
 *
 * 阶段尚未开始时，主工作区不应是一片空白——用户不知道这一步要产出什么、
 * 检查什么、下一步该点哪里。这张卡把「输入 / 产出 / 检查」三件事摊开，
 * 并给出两条起步路径：
 *   - 开始此阶段：直接驱动 agent 按清单产出
 *   - 先和 agent 讨论：先聊需求再启动（旧原型缺失的能力）
 *
 * 它是**纯展示**：所有动作由上层注入，方便单测。
 */
export interface StageGuideProps {
  stage: Stage;
  /** 输入依赖是否就绪（上游已签署）。 */
  ready: boolean;
  readyHint?: string;
  /** 该阶段声明的检查项数量（若有）。 */
  checkCount?: number;
  busy: boolean;
  connected: boolean;
  onStart: () => void;
  onDiscuss: () => void;
}

export interface StageGuideFacts {
  /** 阶段编号 */
  id: number;
  name: string;
  /** 阶段一句话目标（当前由状态推导，未配置时为通用描述） */
  goal: string;
  /** 产出提示（按阶段给出，便于 agent 与用户对齐） */
  outputs: string[];
}

const STAGE_GOAL: Record<number, string> = {
  1: "说清做什么游戏、给谁做、为什么值得做",
  2: "建立世界观与术语，保证后续文档用词一致",
  3: "定下设计支柱与三层核心循环",
  4: "数值表可解析、属性唯一、成长单调、经济平衡",
  5: "五关递进的难度与节奏曲线",
  6: "角色/怪物设计完整，剪影可区分",
  7: "AI 素材配方可复现、命名规范",
  8: "序列帧连续、抠像干净、循环无缝",
  9: "引擎工程可构建、回放确定",
  10: "十阶段验收通过，Demo 可玩",
};

const STAGE_OUTPUTS: Record<number, string[]> = {
  1: ["01_pitch.md", "01_competitors.md", "01_scope.md", "01_type_decision.md"],
  2: ["02_lore.md", "02_术语表.csv", "02_势力.csv"],
  3: ["03_GDD.md"],
  4: ["04_属性表.csv", "04_实体表.csv", "04_公式表.csv", "04_成长曲线.csv", "04_掉落经济表.csv"],
  5: ["05_关卡设计文档.md", "05_难度曲线.csv", "05_节奏曲线.csv"],
  6: ["06_角色设计.md", "06_怪物设计.md", "06_角色表.csv"],
  7: ["07_素材/", "07_配方库.json"],
  8: ["08_sprites/", "08_动画配置表.json", "08_reports/report.json"],
  9: ["game/package.json", "game/src/"],
  10: ["10_验收报告.md", "10_demo拼图.png"],
};

/** 推导引导卡事实（纯函数，可单测）。 */
export function deriveGuide(stage: Stage): StageGuideFacts {
  return {
    id: stage.id,
    name: stage.name,
    goal: STAGE_GOAL[stage.id] ?? "按该阶段检查项补齐产出",
    outputs: STAGE_OUTPUTS[stage.id] ?? [],
  };
}

export function StageGuide({
  stage,
  ready,
  readyHint,
  checkCount,
  busy,
  connected,
  onStart,
  onDiscuss,
}: StageGuideProps) {
  const facts = deriveGuide(stage);
  return (
    <section className="panel stageguide" aria-label="阶段引导">
      <div className="stageguide__badge">{facts.id}</div>
      <h2 className="stageguide__title">{facts.name}</h2>
      <p className="stageguide__goal">{facts.goal}</p>

      <dl className="stageguide__facts">
        <div>
          <dt>输入</dt>
          <dd>
            {ready ? (
              <span className="stageguide__ok">上游已就绪</span>
            ) : (
              <span className="stageguide__wait">{readyHint || "等待上游阶段签署"}</span>
            )}
          </dd>
        </div>
        {facts.outputs.length > 0 ? (
          <div>
            <dt>产出</dt>
            <dd className="stageguide__outputs">
              {facts.outputs.map((o) => (
                <code key={o}>{o}</code>
              ))}
            </dd>
          </div>
        ) : null}
        <div>
          <dt>检查</dt>
          <dd>
            {checkCount && checkCount > 0
              ? `${checkCount} 项门禁检查（L0 存在性 / L1 确定性 / L2 视觉）`
              : "启动后由门禁引擎求值"}
          </dd>
        </div>
      </dl>

      <div className="stageguide__actions">
        <button type="button" className="primary" disabled={busy || !connected} onClick={onStart}>
          ▶ 开始此阶段
        </button>
        <button type="button" disabled={busy || !connected} onClick={onDiscuss}>
          ✎ 先和 agent 讨论
        </button>
      </div>
      {!connected ? <p className="hint">核心未连接：请从桌面壳启动。</p> : null}
    </section>
  );
}
