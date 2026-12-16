import { readFileSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const coreMain = join(here, "../../../cmd/gameflow-core/main.go");
const protocol = join(here, "protocol.ts");

/**
 * 契约一致性守护（docs/06 §3.7）。
 *
 * Core 的命令集与前端协议集会各自演进，最容易出的问题是：
 * **前端发了一个 Core 不认的命令**（用户点了按钮什么也没发生，且没有报错）。
 * 这个测试从源码里提取两边的命令名并比对，发现漂移就失败。
 */
function extractCoreCommands(): Set<string> {
  const src = readFileSync(coreMain, "utf8");
  const out = new Set<string>();
  for (const m of src.matchAll(/case "([a-z]+\/[a-z.]+)":/g)) out.add(m[1]!);
  return out;
}

function extractFrontendCommands(): Set<string> {
  const src = readFileSync(protocol, "utf8");
  const out = new Set<string>();
  for (const m of src.matchAll(/type:\s*"([a-z]+\/[a-z.]+)"/g)) out.add(m[1]!);
  return out;
}

describe("命令契约一致性", () => {
  const core = extractCoreCommands();
  const front = extractFrontendCommands();

  it("能从源码提取到两边的命令（防止正则失效导致假通过）", () => {
    expect(core.size).toBeGreaterThan(20);
    expect(front.size).toBeGreaterThan(20);
  });

  it("前端发出的每个命令 Core 都必须支持", () => {
    const unsupported = [...front].filter((c) => !core.has(c));
    expect(unsupported).toEqual([]);
  });

  it("Core 的关键命令都已在前端协议登记", () => {
    // 这些是 UI 必须能触发的核心命令
    const required = [
      "project/init",
      "session/open",
      "session/prompt",
      "gate/run",
      "review/submit",
      "signoff/sign",
      "stage/diagnose",
      "run/milestone",
    ];
    const missing = required.filter((c) => !front.has(c));
    expect(missing).toEqual([]);
  });
});
