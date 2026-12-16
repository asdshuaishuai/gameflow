import { useMemo, useState } from "react";
import type { CanvasCombined, CanvasNode, CanvasNodeType } from "../bridge/protocol";

export interface CanvasViewProps {
  data: CanvasCombined | null;
  loading?: boolean;
  error?: string;
  onSelect?: (node: CanvasNode) => void;
  onSendToAgent?: (node: CanvasNode) => void;
  onRegenerate?: (node: CanvasNode) => void;
}

/** 节点类型的中文标签与配色（docs/04 §1.6 的类型角标）。 */
export const NODE_TYPE_LABEL: Record<CanvasNodeType, string> = {
  image: "图",
  media: "媒体",
  shot: "分镜",
  note: "批注",
  param: "数值",
  doc: "文档",
  frame_seq: "序列帧",
};

export interface PositionedNode {
  node: CanvasNode;
  x: number;
  y: number;
  width: number;
  height: number;
  stale: boolean;
  missingRef: boolean;
}

/**
 * 把语义节点 + 布局合并成可渲染的带位置节点。
 *
 * 布局缺失时用简单网格兜底——**只影响显示，不改磁盘**（语义/布局分离）；
 * UI 拖动才会写 editor/，这里不涉及写。
 */
export function positionNodes(data: CanvasCombined | null): PositionedNode[] {
  if (!data) return [];
  const staleIDs = new Set((data.stale ?? []).map((s) => s.nodeId));
  const missingRefs = new Set((data.missingRefs ?? []).map((m) => m.split(" → ")[1] ?? ""));

  const cols = 4;
  // 同样要容忍 nodes 为 null（项目刚初始化时 Core 返回 null，不是 []）。
  return (data.board.nodes ?? []).map((node, i) => {
    const pos = data.layout?.nodes?.[node.id];
    const x = pos?.x ?? (i % cols) * 240;
    const y = pos?.y ?? Math.floor(i / cols) * 180;
    const refPath = node.ref?.split("#")[0] ?? "";
    return {
      node,
      x,
      y,
      width: pos?.width ?? 200,
      height: pos?.height ?? 140,
      stale: staleIDs.has(node.id),
      missingRef: Boolean(refPath) && missingRefs.has(refPath),
    };
  });
}

/**
 * 计算把内容缩到目标宽度所需的缩放比（上限 1，不放大）。
 *
 * 为什么不直接横向滚动：概念板通常 3–5 列、每列 240px，
 * 默认视口能看到约 2.4 列——用户必须拖动才能看全，而"看全"正是画布的价值。
 * 缩放到贴合比拖动更贴近使用意图。
 */
function scaleOf(nodes: { x: number; width: number }[], target: number): string {
  if (nodes.length === 0) return "1";
  const right = Math.max(...nodes.map((n) => n.x + n.width)) + 40;
  const s = Math.min(1, target / right);
  return String(Math.max(0.55, Number(s.toFixed(3))));
}

/** 选中节点时，高亮它的上下游（docs/04 §1.6 的 hover 高亮上下游）。 */
export function relatedNodeIDs(nodes: CanvasNode[], selected: string | null): Set<string> {
  const out = new Set<string>();
  if (!selected) return out;
  for (const n of nodes) {
    if (n.id === selected) {
      for (const up of n.upstream ?? []) out.add(up);
      continue;
    }
    if ((n.upstream ?? []).includes(selected)) out.add(n.id);
  }
  return out;
}

/**
 * 画布视图（docs/04 §1）。
 *
 * M3 阶段只做"读 + 选中 + 诊断展示"：拖拽写布局需要 xyflow 与写回 IPC，
 * 留到下一步；语义编辑请走 MCP 工具（它带乐观并发与幂等）。
 */
export function CanvasView({ data, loading, error, onSelect, onSendToAgent, onRegenerate }: CanvasViewProps) {
  const [selected, setSelected] = useState<string | null>(null);
  const nodes = useMemo(() => positionNodes(data), [data]);
  /** 节点 id → 实际渲染坐标（连线要用同一套坐标，否则会错位）。 */
  const posById = useMemo(
    () => new Map(nodes.map((n) => [n.node.id, n])),
    [nodes],
  );
  const related = useMemo(
    () => relatedNodeIDs(data?.board.nodes ?? [], selected),
    [data, selected],
  );

  if (!data) {
    return (
      <section className="panel" aria-label="画布">
        <h2>画布</h2>
        <p className="hint">
          {loading ? "加载中…" : "还没有画板。agent 可通过 gameflow_canvas_upsert_node 建板加节点。"}
        </p>
      </section>
    );
  }

  // Core 在项目刚初始化、画板还没建时返回 nodes/edges = null（不是空数组）。
  // 早期直接 `.find` / `.length` → 整个应用白屏（React 根渲染抛错）。
  // 这类"后端返回 null vs [] 不一致"必须在前端归一化，不能指望每个调用点都记得判空。
  const rawNodes = data.board.nodes ?? [];
  const rawEdges = data.board.edges ?? [];
  const selectedNode = rawNodes.find((n) => n.id === selected) ?? null;
  const staleCount = data.stale?.length ?? 0;

  return (
    <section className="panel canvasview" aria-label="画布">
      <header className="cv__head">
        <h2>{data.board.title}</h2>
        <span className="hint">
          {rawNodes.length} 节点 · {rawEdges.length} 边 · rev {data.board.revision}
        </span>
        {staleCount > 0 ? (
          <span className="badge badge--stale" title="上游内容已变更">
            ⟳ {staleCount} 个节点过时
          </span>
        ) : null}
      </header>

      {error ? <p className="notice notice--error">{error}</p> : null}
      {(data.problems ?? []).map((p) => (
        <p key={p} className="notice">
          {p}
        </p>
      ))}
      {data.missingRefs && data.missingRefs.length > 0 ? (
        <p className="notice notice--error">
          {data.missingRefs.length} 个引用文件缺失：{data.missingRefs.slice(0, 3).join("、")}
          {data.missingRefs.length > 3 ? " …" : ""}
        </p>
      ) : null}

      <div
        className="cv__surface"
        role="group"
        aria-label="画布区域"
        style={{
          // 让画布内容自动缩放到可视区，而不是让用户横向拖——
          // 概念板通常 3–5 列，缩一缩正好看全，拖动反而费事。
          ["--cv-scale" as string]: scaleOf(nodes, 940),
        }}
      >
        <div
          className="cv__world"
          style={{ transform: `scale(var(--cv-scale, 1))`, transformOrigin: "0 0" }}
        >
        {/* 连线层：**必须画**。早期只渲染节点不画边，画布看起来是
            "一堆孤立方块"，完全看不出谁依赖谁——而依赖关系正是画布的价值。 */}
        <svg className="cv__edges" aria-hidden>
          {rawEdges.map((e, i) => {
            // 用**真实布局坐标**（positionNodes 的结果），而不是兜底值——
            // 否则连线会与节点错位。
            const a = posById.get(e.from);
            const b = posById.get(e.to);
            if (!a || !b) return null;
            // 从源节点右边缘 → 目标节点左边缘。目标是同列或左侧时，
            // 改为从上/下边缘绕行，避免线穿过节点本体。
            let x1 = a.x + a.width;
            let y1 = a.y + a.height / 2;
            let x2 = b.x;
            let y2 = b.y + b.height / 2;
            let mx = (x1 + x2) / 2;
            if (x2 < x1) {
              // 目标在左侧（回环）：从源顶部出来，绕上去
              x1 = a.x + a.width / 2;
              y1 = a.y;
              x2 = b.x + b.width / 2;
              y2 = b.y + b.height;
              mx = (x1 + x2) / 2;
            } else if (Math.abs(x2 - x1) < 8) {
              // 垂直对齐：直接竖连
              x1 = a.x + a.width / 2;
              y1 = a.y + a.height;
              x2 = b.x + b.width / 2;
              y2 = b.y;
            }
            const d = `M ${x1} ${y1} L ${mx} ${y1} L ${mx} ${y2} L ${x2} ${y2}`;
            return (
              <g key={i} className="cv__edge">
                <path d={d} />
                <circle cx={x2} cy={y2} r={4} />
              </g>
            );
          })}
        </svg>
        {/* 空画布要给出引导：否则一块空白区域看起来像"加载失败" */}
        {nodes.length === 0 ? (
          <div className="cv__empty">
            <p className="cv__empty-title">画布还是空的</p>
            <p className="cv__empty-hint">
              让 agent 通过 <code>gameflow_canvas_upsert_node</code> 画出概念关系，
              或在对话里描述"有哪些系统、谁依赖谁"，它会替你落成节点。
            </p>
          </div>
        ) : null}
        {nodes.map(({ node, x, y, width, height, stale, missingRef }) => {
          const isSel = node.id === selected;
          const isRel = related.has(node.id);
          return (
            <button
              key={node.id}
              type="button"
              className={
                "cv__node" +
                (isSel ? " cv__node--selected" : "") +
                (isRel ? " cv__node--related" : "") +
                (stale ? " cv__node--stale" : "")
              }
              style={{ left: x, top: y, width, height }}
              data-type={node.type}
              onClick={() => {
                setSelected(node.id);
                onSelect?.(node);
              }}
              title={node.ref || node.title}
            >
              <span className="cv__type">{NODE_TYPE_LABEL[node.type]}</span>
              <span className="cv__title">{node.title || node.id}</span>
              {node.ref ? <span className="cv__ref">{node.ref}</span> : null}
              {stale ? (
                <span className="cv__stale" title="上游已变更">
                  ⟳
                </span>
              ) : null}
              {missingRef ? (
                <span className="cv__missing" title="引用文件缺失">
                  !
                </span>
              ) : null}
            </button>
          );
        })}
        </div>
      </div>

      {selectedNode ? (
        <div className="cv__detail">
          <strong>{selectedNode.title}</strong>
          <span className="hint">
            {" "}
            {NODE_TYPE_LABEL[selectedNode.type]} · {selectedNode.id}
          </span>
          {data.stale?.find((s) => s.nodeId === selectedNode.id) ? (
            <p className="hint">
              上游已变更：
              {(data.stale.find((s) => s.nodeId === selectedNode.id)?.changed ?? []).join("、")}
            </p>
          ) : null}
          <div className="cv__actions">
            {onSendToAgent ? (
              <button type="button" onClick={() => onSendToAgent(selectedNode)}>
                发给 agent
              </button>
            ) : null}
            {onRegenerate ? (
              <button
                type="button"
                onClick={() => onRegenerate(selectedNode)}
                disabled={!data.stale?.some((s) => s.nodeId === selectedNode.id)}
                title="仅当上游已变更时可用"
              >
                从这里重新生成
              </button>
            ) : null}
          </div>
        </div>
      ) : null}
    </section>
  );
}
