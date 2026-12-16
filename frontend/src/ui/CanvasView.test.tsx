import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { CanvasView, NODE_TYPE_LABEL, positionNodes, relatedNodeIDs } from "./CanvasView";
import type { CanvasCombined, CanvasNode } from "../bridge/protocol";

const N = (id: string, over: Partial<CanvasNode> = {}): CanvasNode => ({
  id, type: "image", title: "节点" + id.slice(-2), ref: "a.png", ...over,
});

const data: CanvasCombined = {
  board: {
    schemaVersion: 1, revision: 7, id: "b_concept", title: "主角团概念板",
    nodes: [
      N("01HZ3K8N9VXQ2R7M4T6B8C0D01", { title: "定妆照", ref: "context/07_素材/a.png" }),
      N("01HZ3K8N9VXQ2R7M4T6B8C0D02", {
        title: "衍生图", ref: "context/07_素材/b.png",
        upstream: ["01HZ3K8N9VXQ2R7M4T6B8C0D01"],
      }),
      N("01HZ3K8N9VXQ2R7M4T6B8C0D03", { type: "note", title: "批注", text: "改这里" }),
    ],
    edges: [
      { id: "01HZ3K8N9VXQ2R7M4T6B8C0E01", from: "01HZ3K8N9VXQ2R7M4T6B8C0D01", to: "01HZ3K8N9VXQ2R7M4T6B8C0D02", label: "derives" },
    ],
  },
  layout: {
    schemaVersion: 1, revision: 3, boardId: "b_concept",
    nodes: { "01HZ3K8N9VXQ2R7M4T6B8C0D01": { x: 10, y: 20, width: 180, height: 120 } },
    viewport: { x: 0, y: 0, zoom: 1 },
  },
  stale: [{ nodeId: "01HZ3K8N9VXQ2R7M4T6B8C0D02", title: "衍生图", changed: ["01HZ3K8N9VXQ2R7M4T6B8C0D01"] }],
  missingRefs: ["01HZ3K8N9VXQ2R7M4T6B8C0D03 → context/07_素材/b.png"],
};

describe("positionNodes", () => {
  it("有布局时用布局坐标，缺布局时网格兜底", () => {
    const pos = positionNodes(data);
    const first = pos.find((p) => p.node.title === "定妆照")!;
    expect(first.x).toBe(10);
    expect(first.y).toBe(20);
    const third = pos.find((p) => p.node.title === "批注")!;
    expect(third.x).toBeGreaterThanOrEqual(0); // 网格兜底
  });

  it("标记 stale 与缺失引用", () => {
    const pos = positionNodes(data);
    expect(pos.find((p) => p.node.title === "衍生图")!.stale).toBe(true);
    expect(pos.find((p) => p.node.title === "定妆照")!.stale).toBe(false);
  });

  it("无数据返回空", () => {
    expect(positionNodes(null)).toEqual([]);
  });
});

describe("relatedNodeIDs", () => {
  it("选中节点时返回其上游与下游", () => {
    const ids = relatedNodeIDs(data.board.nodes, "01HZ3K8N9VXQ2R7M4T6B8C0D01");
    expect(ids.has("01HZ3K8N9VXQ2R7M4T6B8C0D02")).toBe(true); // 下游
    const down = relatedNodeIDs(data.board.nodes, "01HZ3K8N9VXQ2R7M4T6B8C0D02");
    expect(down.has("01HZ3K8N9VXQ2R7M4T6B8C0D01")).toBe(true); // 上游
  });

  it("未选中返回空", () => {
    expect(relatedNodeIDs(data.board.nodes, null).size).toBe(0);
  });
});

describe("CanvasView", () => {
  it("渲染标题、节点数与边数", () => {
    render(<CanvasView data={data} />);
    expect(screen.getByText("主角团概念板")).toBeInTheDocument();
    expect(screen.getByText(/3 节点 · 1 边/)).toBeInTheDocument();
  });

  it("显示过时角标与缺失引用提示", () => {
    render(<CanvasView data={data} />);
    expect(screen.getByText(/1 个节点过时/)).toBeInTheDocument();
    expect(screen.getByText(/1 个引用文件缺失/)).toBeInTheDocument();
  });

  it("点击节点展示详情与可用动作", async () => {
    const onSelect = vi.fn();
    render(<CanvasView data={data} onSelect={onSelect} onSendToAgent={() => {}} onRegenerate={() => {}} />);
    await userEvent.click(screen.getByText("衍生图"));
    expect(onSelect).toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "发给 agent" })).toBeInTheDocument();
    // stale 节点可"从这里重新生成"
    expect(screen.getByRole("button", { name: "从这里重新生成" })).toBeEnabled();
  });

  it("非 stale 节点的「重新生成」禁用", async () => {
    render(<CanvasView data={data} onRegenerate={() => {}} />);
    await userEvent.click(screen.getByText("定妆照"));
    expect(screen.getByRole("button", { name: "从这里重新生成" })).toBeDisabled();
  });

  it("无画板时给出空态", () => {
    render(<CanvasView data={null} />);
    expect(screen.getByText(/还没有画板/)).toBeInTheDocument();
  });

  it("节点类型有中文角标", () => {
    expect(NODE_TYPE_LABEL.image).toBe("图");
    expect(NODE_TYPE_LABEL.frame_seq).toBe("序列帧");
    expect(NODE_TYPE_LABEL.note).toBe("批注");
  });
});

describe("画布连线（第 122 轮）", () => {
  // 缺陷：`rawEdges` 从 Core 拿到后**从未渲染**——画布只有一堆孤立方块，
   // 完全看不出谁依赖谁，而依赖关系正是画布的价值。
  const board = {
    schemaVersion: 1,
    revision: 1,
    id: "b_concept",
    title: "概念板",
    nodes: [
      { id: "n1", type: "text" as const, title: "A" },
      { id: "n2", type: "text" as const, title: "B" },
    ],
    edges: [{ from: "n1", to: "n2" }],
  };
  const data = {
    board,
    layout: {
      schemaVersion: 1,
      revision: 1,
      boardId: "b_concept",
      nodes: {
        n1: { x: 0, y: 0, width: 200, height: 100 },
        n2: { x: 300, y: 200, width: 200, height: 100 },
      },
      viewport: { zoom: 1, x: 0, y: 0 },
    },
  } as unknown as CanvasCombined;

  it("有边时必须画出 SVG 连线", () => {
    const { container } = render(<CanvasView data={data} />);
    const paths = container.querySelectorAll(".cv__edge path");
    expect(paths.length).toBe(1);
    // 路径必须有实际坐标，不能是空 d
    const d = paths[0]!.getAttribute("d") ?? "";
    expect(d).toMatch(/^M \d/);
  });

  it("无节点时不画连线也不崩", () => {
    const empty = {
      board: { ...board, nodes: [], edges: [] },
      layout: { ...data.layout, nodes: {} },
    } as unknown as CanvasCombined;
    const { container } = render(<CanvasView data={empty} />);
    expect(container.querySelectorAll(".cv__edge path").length).toBe(0);
    // 空画布要给引导，不能只是一片白
    expect(container.textContent).toContain("画布还是空的");
  });

  it("节点尺寸严格按布局值（不能被 button 默认样式撑开）", () => {
    const { container } = render(<CanvasView data={data} />);
    const node = container.querySelector(".cv__node") as HTMLElement;
    expect(node.style.width).toBe("200px");
    expect(node.style.height).toBe("100px");
  });
});
