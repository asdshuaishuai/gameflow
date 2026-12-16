import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import type { HelloResult } from "../bridge/protocol";

const here = dirname(fileURLToPath(import.meta.url));

/**
 * agent 侧工具缺失提示的守护（第 73 轮）。
 *
 * 这是一个"静默失效"场景：漏传 --tools-bin 时 agent 能连上、能对话，
 * 但拿不到 gameflow_* 工具——它只能凭空写文件，无法自检门禁、无法提交审查。
 *
 * 界面若不提示，用户看到的是"agent 很努力但阶段推不动"，无从排查。
 */
describe("agent 工具未就绪提示", () => {
  const app = readFileSync(join(here, "../App.tsx"), "utf8");

  it("App 读取 hello.agentTools", () => {
    expect(app).toContain("hello.agentTools");
  });

  it("未配置时渲染警告（不只是 console 打印）", () => {
    expect(app).toMatch(/!hello\.agentTools\.configured/);
    expect(app).toContain("agent 工具未就绪");
  });

  it("警告带 title（悬停可见具体 hint）", () => {
    expect(app).toMatch(/title=\{hello\.agentTools\.hint\}/);
  });

  it("类型定义包含可选的 agentTools", () => {
    const proto = readFileSync(join(here, "../bridge/protocol.ts"), "utf8");
    expect(proto).toMatch(/agentTools\?:\s*\{/);
    expect(proto).toMatch(/configured:\s*boolean/);
  });

  it("警告样式使用琥珀色（与'需要用户处理'一致）", () => {
    const css = readFileSync(join(here, "../styles.css"), "utf8");
    expect(css).toMatch(/\.topbar__warn[\s\S]{0,120}#ffc857/);
  });

  it("形态：configured=true 时不显示警告", () => {
    const hello: HelloResult = {
      protocolVersion: 1, coreVersion: "0.1.0", projectRoot: "/p",
      capabilities: [], revision: 0,
      agentTools: { configured: true, path: "/usr/bin/gameflow-tools" },
    };
    // 条件表达式：只有 configured 为 false 才渲染
    const shouldWarn = Boolean(hello.agentTools && !hello.agentTools.configured);
    expect(shouldWarn).toBe(false);
  });

  it("形态：hint 缺失时仍显示警告（不能因缺 hint 就静默）", () => {
    const hello: HelloResult = {
      protocolVersion: 1, coreVersion: "0.1.0", projectRoot: "/p",
      capabilities: [], revision: 0,
      agentTools: { configured: false },
    };
    const shouldWarn = Boolean(hello.agentTools && !hello.agentTools.configured);
    expect(shouldWarn).toBe(true);
  });
});
