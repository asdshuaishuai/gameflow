import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { EvidenceCard } from "./EvidenceCard";
import type { GateReport, Stage } from "../bridge/protocol";

/**
 * 证据可展开的守护（docs/05 §6）。
 *
 * 规范原文：「任何一条 `blocking` 检查都能点开看到它的证据
 * （文件 / 指标 / 截图 / 轨迹），不允许只有"通过"两个字。」
 *
 * 缺陷（第 80 轮发现）：后端一直产出 `evidence`（metric/file 等），
 * 但证据卡只渲染 `detail` 文本——**证据卡的核心价值就丢了**：
 * 用户看不到"为什么判通过"。
 */

const stage: Stage = {
  schemaVersion: 1, id: 1, name: "立项与类型选择", revision: 1, status: "signed",
  flags: { stale: false, paused: false, needsHuman: false },
  rounds: { production: 0, review: 1 }, sessions: {},
  currentGate: { revision: 1, overall: "pass", path: "gates/1/1.json" },
  currentReview: null, signoff: null, haltedReason: "",
  usage: { inputTokens: 0, outputTokens: 0, costUsd: null, runMs: 0 },
  updatedAt: "",
} as Stage;

const gate: GateReport = {
  schemaVersion: 1, stage: 1, revision: 0, gateRevision: 1,
  evaluatedAt: "2026-12-04T00:00:00Z",
  overall: "pass", blocking: [], warnings: [],
  layers: {
    L0: {
      status: "pass",
      checks: [
        {
          checkId: "s1.pitch.exists", layer: 0, title: "pitch 文档存在",
          severity: "blocking", status: "pass", detail: "1 个文件均存在",
          evidence: [{ kind: "file", label: "存在", value: 910 }],
          durationMs: 0,
        },
        {
          checkId: "s1.pitch.length", layer: 0, title: "pitch ≥ 200 字",
          severity: "blocking", status: "pass", detail: "字符数 306 ≥ 200",
          evidence: [{ kind: "metric", label: "字符数", value: 306 }],
          durationMs: 0,
        },
        {
          checkId: "s1.scope", layer: 0, title: "范围文档存在",
          severity: "blocking", status: "pass", detail: "存在",
          // 无 evidence 的检查项不应渲染证据块
          durationMs: 0,
        },
      ],
    },
    L1: { status: "pass", checks: [] },
    L2: { status: "not_applicable", checks: [] },
    L3: { status: "pending", checks: [] },
  },
  dependsOnFiles: [],
} as unknown as GateReport;

describe("证据可展开", () => {
  it("有 evidence 的检查项渲染可展开的证据块", () => {
    render(<EvidenceCard stage={stage} gate={gate} review={null} busy={false}
        onRunGate={() => {}} onSign={() => {}} />);
    const summaries = screen.getAllByText(/^证据（\d+）$/);
    expect(summaries.length).toBe(2); // 两项有 evidence
  });

  it("证据里显示类型、标签与值", () => {
    render(<EvidenceCard stage={stage} gate={gate} review={null} busy={false}
        onRunGate={() => {}} onSign={() => {}} />);
    expect(screen.getByText("metric")).toBeInTheDocument();
    expect(screen.getByText("字符数")).toBeInTheDocument();
    expect(screen.getByText("306")).toBeInTheDocument();
  });

  it("无 evidence 的检查项不渲染证据块", () => {
    render(<EvidenceCard stage={stage} gate={gate} review={null} busy={false}
        onRunGate={() => {}} onSign={() => {}} />);
    // 3 个检查项，只有 2 个有 evidence
    expect(screen.getAllByText(/^证据（\d+）$/)).toHaveLength(2);
  });

  it("证据是 <details>（可折叠，不占空间）", () => {
    const { container } = render(<EvidenceCard stage={stage} gate={gate} review={null} busy={false}
        onRunGate={() => {}} onSign={() => {}} />);
    const details = container.querySelectorAll("details.check__evidence");
    expect(details).toHaveLength(2);
  });

  it("展开后可见证据内容", async () => {
    const { container } = render(<EvidenceCard stage={stage} gate={gate} review={null} busy={false}
        onRunGate={() => {}} onSign={() => {}} />);
    const first = container.querySelector("details.check__evidence") as HTMLDetailsElement;
    expect(first.open).toBe(false);
    await userEvent.click(first.querySelector("summary")!);
    expect(first.open).toBe(true);
    // 第一个检查项是 s1.pitch.exists，证据为 file/存在/910
    expect(first.textContent).toContain("file");
    expect(first.textContent).toContain("存在");
    expect(first.textContent).toContain("910");
  });
});
